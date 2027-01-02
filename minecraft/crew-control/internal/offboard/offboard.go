// Package offboard moves each draining unit on: it ends the work the unit
// holds, has it return what it carries and lets it leave. All it remembers is
// in the lifecycle record and the work queue, so every step can be taken again
// after a restart of either side.
package offboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

const (
	// DrainTimeout is how long a unit's current task may run on. It is under
	// the unit's own task timeout.
	DrainTimeout = 10 * time.Minute

	// DrainLimit bounds a whole drain, the wait for the task and both
	// returns included. Past it the drain is an operator's to decide, so
	// that none waits for ever.
	DrainLimit = 45 * time.Minute

	// Operator is who the queue records as having asked for the return.
	Operator = "lifecycle"

	// The unit takes no more chests than this.
	maxChests = 8

	// reportFresh is how old an inventory report may be and still let a
	// unit leave on it.
	reportFresh = 10 * time.Second
)

// Chest is a block of the world's return place.
type Chest struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}

// Holding is a unit's own report of what it has on it.
type Holding struct {
	At time.Time
	// Empty is true only of a unit that is in the world, has been sent its
	// inventory and holds, wears and carries in the offhand nothing.
	Empty bool
	// Known says the unit was in the world with its inventory sent.
	Known bool
	// Items names what it has, for the operator.
	Items string
	// GridUnchecked says Empty does not cover the crafting grids, because the
	// unit did not report them.
	GridUnchecked bool
}

// Controller takes the steps. Run it from one goroutine.
type Controller struct {
	Tracker *lifecycle.Tracker
	Work    work.Store
	Chests  func(ctx context.Context, world string) ([]Chest, error)
	Holding func(unit string) (Holding, bool)
	// Wake ends the unit's held poll, so what was queued goes out at once.
	Wake func(unit string)
	// Fighting reports a unit in a duel, which is not drained until it ends.
	Fighting func(unit string) bool
	// Declared is the registry as it stands, for starting a drain on retire.
	Declared func() []Declared
	// Reporting says a unit answered its last poll.
	Reporting func(unit string) bool
	// Cameras closes a unit's camera sockets once it is offboarded.
	Cameras CameraHub
	// Alerts resolves a unit's open alerts as retired.
	Alerts  func(unit string, now time.Time)
	Plots   *Plots
	Log     *logging.Logger
	Timeout time.Duration

	// ended is when each unit's return was first seen to have finished, which
	// an inventory report has to be newer than.
	ended map[string]time.Time

	mu    sync.Mutex
	notes map[string]note
	// left holds, per unit, the drain it has already been told to leave on:
	// once gone it can report nothing more.
	left map[string]time.Time
	// heldLog is why a retirement last did not start a drain, so the same
	// hold is logged once.
	heldLog map[string]string
}

// note is why a drain was waiting, and the state it was waiting in: one moved
// since, by an operator say, is not waiting on that any more.
type note struct {
	why   string
	state lifecycle.State
	since time.Time
}

// Waiting is what a unit's drain was last found waiting on.
func (c *Controller) Waiting(unit string) string {
	r, _ := c.Tracker.Get(unit)
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.notes[unit]
	if n.state != r.State || !n.since.Equal(r.Since) {
		return ""
	}
	return n.why
}

func (c *Controller) note(unit, why string) {
	r, _ := c.Tracker.Get(unit)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.notes == nil {
		c.notes = map[string]note{}
	}
	c.notes[unit] = note{why, r.State, r.Since}
}

// Signal is what a unit's poll is answered with. A unit is told to leave only
// on a fresh report that it holds nothing, since it can pick things up after
// its return; one that reports items is sent back to return them.
func (c *Controller) Signal(unit string) string {
	if s := c.Tracker.Signal(unit); s != lifecycle.SignalLeave {
		return s
	}
	now := time.Now()
	c.recheck(unit, now)
	if s := c.Tracker.Signal(unit); s != lifecycle.SignalLeave {
		return s
	}
	r, ok := c.Tracker.Get(unit)
	if !ok {
		return lifecycle.SignalLeave
	}
	d := r.Draining()
	// An abandoned return leaves the unit its items.
	if d == nil || r.Parked || d.AbandonedBy != "" {
		return lifecycle.SignalLeave
	}
	h, ok := c.Holding(unit)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case ok && h.Known && h.Empty && now.Sub(h.At) <= reportFresh:
		if c.left == nil {
			c.left = map[string]time.Time{}
		}
		c.left[unit] = d.At
	case !c.left[unit].Equal(d.At):
		return lifecycle.SignalDrain
	}
	return lifecycle.SignalLeave
}

// recheck sends a unit that reports items again back to return them.
func (c *Controller) recheck(unit string, now time.Time) {
	if h, ok := c.Holding(unit); ok && h.Known && !h.Empty {
		// Being back with items, it needs a fresh report again to leave.
		c.mu.Lock()
		delete(c.left, unit)
		c.mu.Unlock()
		// An unknown unit has nothing to take back.
		_ = c.Tracker.Unreturned(unit, "the unit reported items again", now)
	}
}

// cancel ends the tasks, asking a unit that holds one only once.
func (c *Controller) cancel(ctx context.Context, unit string, tasks []work.Item) error {
	open, err := c.Work.Open(ctx, unit)
	if err != nil {
		return err
	}
	asked := map[uuid.UUID]bool{}
	for _, it := range open {
		if id, ok := work.CancelTarget(it); ok {
			asked[id] = true
		}
	}
	for _, it := range tasks {
		if it.Kind != work.KindTask || asked[it.ID] {
			continue
		}
		_, cmd, err := c.Work.CancelTask(ctx, unit, it.ID, Operator)
		if err != nil {
			return err
		}
		if cmd != nil {
			c.wake(unit)
		}
	}
	return nil
}

// Run takes a step every interval until ctx ends.
func (c *Controller) Run(ctx context.Context, every time.Duration, report func(error)) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := c.Step(ctx, now); err != nil && report != nil {
				report(err)
			}
		}
	}
}

// Step takes one step for every draining unit. One unit's failure does not
// hold up another.
func (c *Controller) Step(ctx context.Context, now time.Time) error {
	if c.ended == nil {
		c.ended = map[string]time.Time{}
	}
	c.retire(ctx, now)
	c.released(now)
	var errs []error
	for _, r := range c.Tracker.List(false) {
		d := r.Draining()
		if d == nil || r.Parked {
			c.note(r.ID, "")
			if d != nil {
				c.recheck(r.ID, now)
			}
			continue
		}
		if err := c.step(ctx, r, d, now); err != nil {
			c.note(r.ID, err.Error())
			errs = append(errs, fmt.Errorf("%s: %w", r.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (c *Controller) step(ctx context.Context, r lifecycle.Record, d *lifecycle.Drain, now time.Time) error {
	if now.Sub(d.At) > DrainLimit {
		return c.giveUp(ctx, r, now)
	}
	switch {
	case r.State == lifecycle.Draining:
		return c.finishWork(ctx, r.ID, d, now)
	case r.State != lifecycle.Offboarding:
		c.note(r.ID, "the unit has failed: "+r.Reason)
	case d.Returned || d.AbandonedBy != "":
		c.note(r.ID, "the unit has not reported that it left")
	default:
		return c.returnItems(ctx, r, d, now)
	}
	return nil
}

// giveUp ends a drain's open work and leaves it to an operator. A drain
// already left to one is not touched again.
func (c *Controller) giveUp(ctx context.Context, r lifecycle.Record, now time.Time) error {
	why := c.Waiting(r.ID)
	if why == "" {
		why = "out of time"
	}
	// Recorded first, so that a queue that is down does not hide a stuck drain.
	if err := c.Tracker.Stall(r.ID, why, now); err != nil {
		return err
	}
	open, err := c.Work.Open(ctx, r.ID)
	if err != nil {
		return err
	}
	return c.cancel(ctx, r.ID, open)
}

// cancelQueued ends the tasks the unit has not taken and returns those it has.
// A queued job step is left for the scheduler to take back, and counts as held
// until it has.
func (c *Controller) cancelQueued(ctx context.Context, unit string, keep func(work.Item) bool) ([]work.Item, error) {
	open, err := c.Work.Open(ctx, unit)
	if err != nil {
		return nil, err
	}
	var held []work.Item
	for _, it := range open {
		if it.Kind != work.KindTask || keep(it) {
			continue
		}
		if it.JobID != nil && it.State == work.Queued {
			held = append(held, it)
			continue
		}
		now, cancelled, err := c.Work.CancelQueued(ctx, unit, it.ID, "unit_draining")
		if err != nil {
			return nil, err
		}
		if !cancelled && (now.State == work.Delivered || now.State == work.Running) {
			held = append(held, now)
		}
	}
	return held, nil
}

func (c *Controller) finishWork(ctx context.Context, unit string, d *lifecycle.Drain, now time.Time) error {
	held, err := c.cancelQueued(ctx, unit, func(work.Item) bool { return false })
	if err != nil {
		return err
	}
	if len(held) == 0 {
		return c.Tracker.Offboard(unit, now)
	}
	c.note(unit, "a task the unit was given has not ended")
	return c.cancelLate(ctx, unit, d, held, now)
}

// cancelLate ends the tasks a unit was given once they have had their time.
func (c *Controller) cancelLate(ctx context.Context, unit string, d *lifecycle.Drain, held []work.Item, now time.Time) error {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DrainTimeout
	}
	if now.Sub(d.At) < timeout {
		return nil
	}
	return c.cancel(ctx, unit, held)
}

func (c *Controller) returnItems(ctx context.Context, r lifecycle.Record, d *lifecycle.Drain, now time.Time) error {
	held, err := c.cancelQueued(ctx, r.ID, func(it work.Item) bool { return work.IsReturn(it) })
	if err != nil {
		return err
	}
	if len(held) > 0 {
		c.note(r.ID, "a task the unit was given has not ended")
		return c.cancelLate(ctx, r.ID, d, held, now)
	}
	if d.Task == "" {
		return c.queueReturn(ctx, r, now)
	}
	id, err := uuid.Parse(d.Task)
	if err != nil {
		return c.Tracker.ReturnFinished(r.ID, d.Task, false, "the return task has no record", now)
	}
	it, err := c.Work.Get(ctx, id)
	// One pruned from the queue is read as not done, since nothing says how it
	// went.
	if err != nil && !errors.Is(err, work.ErrNotFound) {
		return err
	}
	if err == nil && (it.State == work.Queued || it.State == work.Delivered || it.State == work.Running) {
		delete(c.ended, r.ID)
		if it.State == work.Running {
			c.note(r.ID, "the unit is returning its items")
		} else {
			c.note(r.ID, "the unit has not taken the return task")
		}
		return nil
	}
	c.note(r.ID, "no inventory report since the return ended: the unit is not answering or not in the world")
	seen, ok := c.ended[r.ID]
	if !ok {
		c.ended[r.ID] = now
		return nil
	}
	h, ok := c.Holding(r.ID)
	if !ok || !h.Known || !h.At.After(seen) {
		return nil
	}
	delete(c.ended, r.ID)
	// The report does not cover everything a unit can hold, a crafting table's
	// grid among it, so a return that did not end done has emptied nothing.
	emptied := it.State == work.Done && h.Empty
	why := it.Reason
	switch {
	case why != "" || emptied:
	case !h.Empty:
		why = "the unit still reports items"
	default:
		why = "the return task did not finish"
	}
	return c.Tracker.ReturnFinished(r.ID, d.Task, emptied, why, now)
}

// queueReturn adopts a return already open, which a restart between queueing
// it and recording it leaves behind, and queues one otherwise.
func (c *Controller) queueReturn(ctx context.Context, r lifecycle.Record, now time.Time) error {
	open, err := c.Work.Open(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, it := range open {
		if work.IsReturn(it) {
			return c.Tracker.ReturnQueued(r.ID, it.ID.String(), now)
		}
	}
	chests, err := c.Chests(ctx, r.World)
	if err != nil {
		return fmt.Errorf("return place: %w", err)
	}
	if len(chests) == 0 {
		return errors.New("world has no return chest")
	}
	body, err := json.Marshal(struct {
		Template string  `json:"template"`
		Chests   []Chest `json:"chests"`
	}{work.ReturnTemplate, chests[:min(len(chests), maxChests)]})
	if err != nil {
		return err
	}
	it, err := c.Work.Enqueue(ctx, r.ID, work.KindTask, body, Operator)
	if err != nil {
		return err
	}
	c.wake(r.ID)
	return c.Tracker.ReturnQueued(r.ID, it.ID.String(), now)
}

func (c *Controller) wake(unit string) {
	if c.Wake != nil {
		c.Wake(unit)
	}
}
