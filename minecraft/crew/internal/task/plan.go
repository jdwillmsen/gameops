package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	// MaxPlanSteps bounds WORK_PLAN; a standing rotation is a handful of tasks.
	MaxPlanSteps = 8

	planPoll = 2 * time.Second
	// planRetry spaces out a plan whose yard is spent: a failed step is skipped
	// to the next, but never retried in a tight loop.
	planRetry = 30 * time.Second
	// planPause holds the plan off after somebody else cancels one of its
	// tasks: an operator's stop must stand, not be undone at the next poll.
	planPause = 10 * time.Minute
	// goalBackoff leaves a goal alone after a run that brought it no closer,
	// such as one whose chest is empty, so the steps after it get their turn.
	goalBackoff = 5 * time.Minute
	// spentRest leaves a step alone after a run that found nothing left to do,
	// long enough that a worked-out yard is only looked at now and then.
	spentRest = time.Hour
)

// Step is one entry of WORK_PLAN: a task, and optionally the goal it serves.
type Step struct {
	Task Template
	// Hold, when set, makes the step a goal: it runs only while the unit
	// carries fewer than Count of Item.
	Hold *Hold
}

type Hold struct {
	Item  string `json:"item"`
	Count int    `json:"count"`
}

// ParsePlan reads WORK_PLAN, a JSON array of task bodies as the task API takes
// them, each of which may add a "hold". An empty string is no plan.
func ParsePlan(raw string) ([]Step, error) {
	if raw == "" {
		return nil, nil
	}
	var bodies []json.RawMessage
	if err := json.NewDecoder(bytes.NewReader([]byte(raw))).Decode(&bodies); err != nil {
		return nil, fmt.Errorf("want a JSON array of tasks: %w", err)
	}
	if len(bodies) == 0 || len(bodies) > MaxPlanSteps {
		return nil, fmt.Errorf("want 1 to %d tasks, got %d", MaxPlanSteps, len(bodies))
	}
	plan := make([]Step, len(bodies))
	for i, b := range bodies {
		st, err := parseStep(b)
		if err != nil {
			return nil, fmt.Errorf("task %d: %w", i+1, err)
		}
		plan[i] = st
	}
	return plan, nil
}

func parseStep(body []byte) (Step, error) {
	var st Step
	var fields map[string]json.RawMessage
	// hold is the plan's own field, which the task parser would refuse.
	if err := json.Unmarshal(body, &fields); err == nil {
		if raw, ok := fields["hold"]; ok {
			hold, err := parseHold(raw)
			if err != nil {
				return st, err
			}
			st.Hold = hold
			delete(fields, "hold")
			var rest bytes.Buffer
			if err := json.NewEncoder(&rest).Encode(fields); err != nil {
				return st, err
			}
			body = rest.Bytes()
		}
	}
	t, err := ParseTemplate(body)
	st.Task = t
	return st, err
}

func parseHold(raw []byte) (*Hold, error) {
	var h Hold
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&h); err != nil {
		return nil, fmt.Errorf("hold: %w", err)
	}
	if !itemName.MatchString(h.Item) || h.Count < minQty || h.Count > maxQty {
		return nil, fmt.Errorf("hold: want an item name and a count of %d to %d", minQty, maxQty)
	}
	return &h, nil
}

// Planner gives a unit standing work: whenever the runner has nothing queued
// or running it submits the plan's next task. The first goal whose hold is
// unmet goes first; with none, the steps without a hold run round and round.
// A step whose run got nothing done sits out for a while.
// Work that arrives from elsewhere (the task API, crew-control) preempts it,
// so a plan only ever fills idle time.
type Planner struct {
	r    *Runner
	plan []Step
	now  func() time.Time
	// Gate, when set, holds the plan back from starting a task until it
	// reports true. Set it before Run.
	Gate func() bool

	next  int
	ours  string
	retry time.Time
	// goal is the step ours serves when it is a goal, else -1, and had is what
	// the unit carried of its item when it was submitted. step is the step
	// ours serves of either kind.
	goal, had, step int
	backoff         []time.Time
	// spentUntil is until when a step has nothing left to do.
	spentUntil []time.Time
	// stoodDown is until when somebody else's cancel holds the plan off.
	stoodDown time.Time
	// due is Due's answer, kept for readers on other goroutines.
	due atomic.Bool
}

// Due says whether the plan has work the unit ought to be doing now: it is not
// gated or stood down, and it has a step without a hold or a goal still unmet.
// A step backed off for getting nowhere is still due; one with nothing left to
// do is not.
func (p *Planner) Due() bool { return p.due.Load() }

func (p *Planner) dueNow() bool {
	if p.now().Before(p.stoodDown) || p.Gate != nil && !p.Gate() {
		return false
	}
	snap := p.r.self()
	for i, st := range p.plan {
		// An inventory not yet arrived judges no goal, so the goal stays due.
		if p.now().Before(p.spentUntil[i]) {
			continue
		}
		if st.Hold == nil || snap.InventoryPending || p.carried(snap, i) < st.Hold.Count {
			return true
		}
	}
	return false
}

func NewPlanner(r *Runner, plan []Step) *Planner {
	return &Planner{r: r, plan: plan, now: time.Now, goal: -1, backoff: make([]time.Time, len(plan)), spentUntil: make([]time.Time, len(plan))}
}

// Run polls until ctx ends.
func (p *Planner) Run(ctx context.Context) {
	t := time.NewTicker(planPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.Step()
		}
	}
}

// Step looks at the runner once and submits or yields as needed.
func (p *Planner) Step() {
	var busy, foreign, ourBusy bool
	var ourState string
	var spent, stalled bool
	for _, t := range p.r.List() {
		if t.ID == p.ours {
			ourState, spent, stalled = t.State, t.Spent, t.Stalled
		}
		switch t.State {
		case Queued, Running:
			busy = true
			if t.ID != p.ours {
				foreign = true
			} else {
				ourBusy = true
			}
		}
	}
	if foreign && ourBusy {
		// Somebody's task is waiting behind ours; theirs wins.
		_, _ = p.r.Cancel(p.ours)
		p.ours = ""
		return
	}
	switch ourState {
	case Done:
		if p.goal >= 0 && p.carried(p.r.self(), p.goal) <= p.had {
			p.backOff(p.goal)
		}
		p.ours = ""
	case Failed:
		p.retry = p.now().Add(planRetry)
		if p.goal >= 0 {
			p.backOff(p.goal)
		}
		p.ours = ""
	case Cancelled:
		p.retry = p.now().Add(planPause)
		p.stoodDown = p.retry
		p.ours = ""
	}
	// After the goal's own back-off, which is the shorter of the two.
	if ourState == Done || ourState == Failed {
		switch {
		case spent:
			p.spentUntil[p.step] = p.now().Add(spentRest)
			p.backoff[p.step] = p.spentUntil[p.step]
		case stalled:
			p.backOff(p.step)
		}
	}
	p.due.Store(p.dueNow())
	if busy || p.now().Before(p.retry) || p.Gate != nil && !p.Gate() {
		return
	}
	snap := p.r.self()
	i, ok := p.pick(snap)
	if !ok {
		return
	}
	t, err := p.r.Submit(p.plan[i].Task)
	if errors.Is(err, ErrQueueFull) {
		return
	}
	p.goal = -1
	if p.plan[i].Hold != nil {
		p.goal, p.had = i, p.carried(snap, i)
	} else {
		p.next = (i + 1) % len(p.plan)
	}
	p.step = i
	if err != nil {
		// A template the world rejects now will not pass in a moment either.
		p.retry = p.now().Add(planRetry)
		if p.goal >= 0 {
			p.backOff(p.goal)
		}
		return
	}
	p.ours = t.ID
}

// pick is the step to run now. A unit out of the world looks empty-handed, and
// so does one whose inventory has not arrived, so neither judges a goal: a task
// submitted then would wait in the queue and run whatever the unit turns out to
// carry.
func (p *Planner) pick(snap belief.Snapshot) (int, bool) {
	if !snap.Spawned {
		return 0, false
	}
	now := p.now()
	for i, st := range p.plan {
		if st.Hold == nil {
			continue
		}
		if snap.InventoryPending {
			return 0, false
		}
		if p.carried(snap, i) < st.Hold.Count && !now.Before(p.backoff[i]) {
			return i, true
		}
	}
	for k := range p.plan {
		if i := (p.next + k) % len(p.plan); p.plan[i].Hold == nil && !now.Before(p.backoff[i]) {
			return i, true
		}
	}
	return 0, false
}

func (p *Planner) carried(snap belief.Snapshot, step int) int {
	n := 0
	for _, it := range snap.Inventory {
		if it.Name == p.plan[step].Hold.Item {
			n += it.Count
		}
	}
	return n
}

func (p *Planner) backOff(step int) { p.backoff[step] = p.now().Add(goalBackoff) }
