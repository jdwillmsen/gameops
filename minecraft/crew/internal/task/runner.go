package task

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const (
	Queued    = "queued"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
	Cancelled = "cancelled"

	// MaxQueued bounds waiting tasks so a caller with the token cannot grow
	// memory without limit while the unit is away.
	MaxQueued = 16
	// MaxFinished is how much history List keeps.
	MaxFinished = 50

	tickEvery = 50 * time.Millisecond
	// longHaul is how long a haul runs before its start is logged. A shorter
	// one is told by its finish line alone.
	longHaul = 10 * time.Second
)

var (
	ErrNotFound  = errors.New("no such task")
	ErrFinished  = errors.New("task already finished")
	ErrQueueFull = errors.New("task queue is full")
	ErrDuplicate = errors.New("task id already in use")
	ErrBadID     = errors.New("invalid task id")
)

// validID is the shape of a controller-chosen id: hex and dashes, so a UUID
// fits and nothing else that could be misread downstream does.
var validID = regexp.MustCompile(`^[0-9a-f-]{8,64}$`)

// Task is the public record. It deliberately omits the request, which holds
// lab coordinates.
type Task struct {
	ID       string `json:"id"`
	Template string `json:"template"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	// ReasonCode is Reason's closed code, set on failures only. It is
	// additive: an older controller ignores it, an older unit omits it.
	ReasonCode string `json:"reason_code,omitempty"`
	Skill      string `json:"skill,omitempty"`
	// Item and Qty are what the task gathers; Progress counts toward Qty. A
	// haul has no single item: its Qty is the total to move.
	Item     string `json:"item,omitempty"`
	Qty      int    `json:"qty,omitempty"`
	Progress int    `json:"progress"`
	// Spent says the task found nothing left to do, and Stalled that it got
	// nothing done for a reason that may pass.
	Spent   bool `json:"-"`
	Stalled bool `json:"-"`
	// Waiting says what a running task is held up by, when only the world or
	// a person can change it. The time it lasts is not the task's, unless
	// other work is queued behind it.
	Waiting string    `json:"waiting,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Seen is the last chest the task's skills closed. It names a chest, so it
	// stays out of the public record and goes only to the controller.
	Seen *skill.ChestSeen `json:"-"`
	// Blocks is the box the task's skills last observed. It maps the world,
	// so it stays out of the public record and goes only to the controller.
	Blocks *skill.Blocks `json:"-"`
	// Build is what a build_blueprint task has stamped so far, or with a dry
	// run would stamp. It names blocks and counts, never cells.
	Build *skill.BuildReport `json:"build,omitempty"`
}

// Reflex is what the unit does on its own: fight or flee when threatened, and
// keep itself ticking and alive-looking when it has no task. The runner calls
// every method from the goroutine that steps it.
type Reflex interface {
	// Engaged advances the reflex's clock by one tick and says whether the
	// unit must fight or flee this tick instead of working or idling.
	Engaged(act.Pose, belief.Snapshot) bool
	// Swimming says whether the unit is in water, which it leaves before it
	// does anything else; Swim sends that tick's one input.
	Swimming(act.Pose) bool
	Swim(context.Context, skill.Actuator) error
	// Tending says whether the unit has something to see to, such as a meal or
	// a chest to rearm from, before its task or its idling. It is asked only
	// when the unit is not engaged, and working says a task is running, which
	// some errands never interrupt.
	Tending(s belief.Snapshot, working bool) bool
	// Fight, Tend and Idle each send exactly one input.
	Fight(context.Context, skill.Actuator, belief.Snapshot) error
	Tend(context.Context, skill.Actuator, belief.Snapshot) error
	Idle(context.Context, skill.Actuator) error
	// Cancel drops an idle walk because a task is about to start.
	Cancel()
	// Reset forgets everything about the last fight or walk.
	Reset()
}

type entry struct {
	Task
	item string
	// base is how much of the item the unit held when the task started, so
	// progress counts what the task gathered and not the whole stack carried.
	base    int
	skills  []skill.Skill
	idx     int
	started time.Time
	ready   bool
	// fought is the time the reflex had the unit, in a fight or at a meal,
	// which the timeout does not count.
	fought time.Duration
	// resume is set when the reflex interrupted the skill, so it picks up
	// where it left off instead of starting over.
	resume bool
	// startLogged says a long haul's start is already in the log.
	startLogged bool
}

type Runner struct {
	newSkills func(Template) ([]skill.Skill, error)
	self      func() belief.Snapshot
	timeout   time.Duration
	log       skill.Logger
	role      string
	now       func() time.Time

	mu      sync.Mutex
	act     skill.Actuator
	entries []*entry // creation order
	cur     *entry
	// pending is the skill of a task cancelled or timed out mid-run. Its
	// cleanup sends inputs, so it runs on the stepping goroutine, once, before
	// anything else uses the actuator.
	pending skill.Stopper
	reflex  Reflex
	cleanup func() (skill.Skill, bool)
	// uncleaned hears of a cleanup that ended without finishing.
	uncleaned func()
	// cleanupDeaths counts deaths during cleanup since one last ended any
	// other way.
	cleanupDeaths int
	// resetReflex defers Reset to the stepping goroutine, which owns the
	// reflex's state; the read loop only raises the flag.
	resetReflex bool
	prevStep    time.Time

	// observer gets every state or progress change. Changes are queued under
	// mu and delivered by one goroutine at a time, in queue order, with mu
	// released: a slow or re-entrant observer cannot stall the runner, and a
	// task's transitions never arrive inverted. Delivery runs on the stepping
	// goroutine, or on the caller's for Submit and Cancel, unless another
	// goroutine is already delivering, in which case that one does it.
	observer   func(Task)
	outcome    func(state, reasonCode string)
	outbox     []Task
	delivering bool
}

const (
	reasonDied         = "unit died"
	reasonSessionEnded = "session ended"
	// deathsPerFailure is how many cleanups a unit may die in before one is
	// counted, so a block that kills it every time is given up in the end.
	deathsPerFailure = 3
)

func NewRunner(newSkills func(Template) ([]skill.Skill, error), a skill.Actuator, self func() belief.Snapshot, timeout time.Duration, log skill.Logger) *Runner {
	return &Runner{newSkills: newSkills, act: a, self: self, timeout: timeout, log: log, now: time.Now}
}

// SetActuator hands the runner a new session's actuator.
func (r *Runner) SetActuator(a skill.Actuator) {
	r.mu.Lock()
	r.act = a
	r.mu.Unlock()
}

// SetCleanup gives the runner work of the unit's own that goes ahead of the
// queue whenever it is due, such as taking down scaffolding left standing.
// unfinished is called when such a task fails, times out or is cancelled.
func (r *Runner) SetCleanup(due func() (skill.Skill, bool), unfinished func()) {
	r.mu.Lock()
	r.cleanup, r.uncleaned = due, unfinished
	r.mu.Unlock()
}

// dueCleanup adds the cleanup task when one is due. It must be called with mu
// held.
func (r *Runner) dueCleanup() *entry {
	if r.cleanup == nil {
		return nil
	}
	sk, due := r.cleanup()
	if !due {
		return nil
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil
	}
	now := r.now()
	e := &entry{Task: Task{ID: hex.EncodeToString(b[:]), Template: removeScaffoldTemplate, State: Queued, Created: now, Updated: now}, skills: []skill.Skill{sk}}
	r.entries = append(r.entries, e)
	r.logEvent("task_submitted", e)
	return e
}

// SetReflex gives the runner the unit's own behaviour. Without one a unit with
// no task only sends an input-less tick.
func (r *Runner) SetReflex(x Reflex) {
	r.mu.Lock()
	r.reflex = x
	r.mu.Unlock()
}

// SetOutcome sets who hears how each task that ran ended. reasonCode is empty
// unless it failed. The callback must not call back into the runner.
func (r *Runner) SetOutcome(f func(state, reasonCode string)) {
	r.mu.Lock()
	r.outcome = f
	r.mu.Unlock()
}

// Observe sets the one observer, replacing any earlier one.
func (r *Runner) Observe(f func(Task)) {
	r.mu.Lock()
	r.observer = f
	r.mu.Unlock()
}

// notify must be called with mu held, after the entry has changed.
func (r *Runner) notify(e *entry) {
	if r.observer != nil {
		r.outbox = append(r.outbox, e.Task)
	}
}

// flush delivers queued changes. Call it with mu released.
func (r *Runner) flush() {
	r.mu.Lock()
	if r.delivering {
		r.mu.Unlock()
		return
	}
	r.delivering = true
	for len(r.outbox) > 0 {
		batch, f := r.outbox, r.observer
		r.outbox = nil
		r.mu.Unlock()
		if f != nil {
			for _, t := range batch {
				f(t)
			}
		}
		r.mu.Lock()
	}
	r.delivering = false
	r.mu.Unlock()
}

func (r *Runner) Submit(t Template) (Task, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Task{}, err
	}
	return r.submit(hex.EncodeToString(b[:]), t)
}

// SubmitAs is Submit with an id the caller chose, so an external controller
// can name its work and find it again.
func (r *Runner) SubmitAs(id string, t Template) (Task, error) {
	if !validID.MatchString(id) {
		return Task{}, ErrBadID
	}
	return r.submit(id, t)
}

func (r *Runner) submit(id string, t Template) (Task, error) {
	r.mu.Lock()
	err := r.admits(t)
	r.mu.Unlock()
	if err != nil {
		return Task{}, err
	}
	skills, err := r.newSkills(t)
	if err != nil {
		return Task{}, err
	}
	defer r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.find(id) != nil {
		return Task{}, ErrDuplicate
	}
	queued := 0
	for _, e := range r.entries {
		if e.State == Queued {
			queued++
		}
	}
	if queued >= MaxQueued {
		return Task{}, ErrQueueFull
	}
	now := r.now()
	e := &entry{Task: Task{ID: id, Template: t.Template, State: Queued, Item: t.Item, Qty: t.Qty, Created: now, Updated: now}, item: t.Item, skills: skills}
	r.entries = append(r.entries, e)
	// A standing plan hauls every couple of seconds, so five lines a haul push
	// everything else out of the log within hours.
	if e.Template != haulTemplate {
		r.logEvent("task_submitted", e)
	}
	r.notify(e)
	return e.Task, nil
}

func (r *Runner) Cancel(id string) (Task, error) {
	defer r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.find(id)
	if e == nil {
		return Task{}, ErrNotFound
	}
	if e.State != Queued && e.State != Running {
		return Task{}, ErrFinished
	}
	r.abandon(e, Cancelled, "")
	return e.Task, nil
}

func (r *Runner) List() []Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Task, len(r.entries))
	for i, e := range r.entries {
		out[i] = e.Task
	}
	return out
}

// SessionEnded fails the running task: the new session starts from a world
// the old task never saw, so resuming it would act on stale assumptions.
func (r *Runner) SessionEnded() {
	defer r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.act = nil
	r.pending = nil // the old actuator is gone
	r.resetReflex = true
	r.failCurrent(reasonSessionEnded)
}

func (r *Runner) Died() {
	defer r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = nil // a dead unit has no chest open and no break running
	r.resetReflex = true
	r.failCurrent(reasonDied)
}

func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.step(ctx)
		}
	}
}

// preempt takes the running task's skill off the unit for the reflex, and
// returns it to stop when it has started. The time away is not the task's. It
// must be called with mu held.
func (r *Runner) preempt(dt time.Duration) skill.Stopper {
	e := r.cur
	if e == nil {
		return nil
	}
	e.fought += dt
	if !e.ready {
		return nil
	}
	e.ready, e.resume = false, true
	stop, _ := e.skills[e.idx].(skill.Stopper)
	return stop
}

// step does one tick of work and makes sure the unit sent exactly one input
// for it. Bedrock only advances a player on client input, so a unit that sent
// nothing would hang in mid-air; one that sent two would run ahead of the
// server.
func (r *Runner) step(ctx context.Context) {
	defer r.flush()
	a, before := r.work(ctx)
	if a == nil || a.Ticks() != before {
		return
	}
	p := a.Pose()
	// A failed write means the session is ending, which the read loop reports.
	_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch})
}

// work does the task bookkeeping and the skill's step. It returns the
// actuator it may have ticked and the tick count before it did, or nil when
// the unit is not in a state to send inputs. The skill's Step runs outside
// the lock because it talks to the server; a cancel that lands meanwhile is
// honoured by dropping the result.
func (r *Runner) work(ctx context.Context) (skill.Actuator, uint64) {
	r.mu.Lock()
	if r.resetReflex {
		r.resetReflex = false
		if r.reflex != nil {
			r.reflex.Reset()
		}
	}
	snap := r.self()
	if !snap.Spawned || snap.Dead || r.act == nil {
		r.pending = nil
		r.mu.Unlock()
		return nil, 0
	}
	a := r.act
	before := a.Ticks()
	now := r.now()
	dt := now.Sub(r.prevStep)
	r.prevStep = now
	if dt <= 0 || dt > time.Second {
		dt = tickEvery
	}
	if st := r.pending; st != nil {
		r.pending = nil
		r.mu.Unlock()
		st.Stop(a)
		return a, before
	}
	// Engaged runs every tick, swimming or not, because it is the reflex's clock.
	engaged := r.reflex != nil && r.reflex.Engaged(a.Pose(), snap)
	if x := r.reflex; x != nil && x.Swimming(a.Pose()) {
		stop := r.preempt(dt)
		setActuatorSkill(a, "swim")
		r.mu.Unlock()
		if stop != nil {
			stop.Stop(a)
			return a, before
		}
		_ = x.Swim(ctx, a)
		return a, before
	}
	if x := r.reflex; engaged {
		stop := r.preempt(dt)
		setActuatorSkill(a, "fight")
		r.mu.Unlock()
		if stop != nil {
			// Stop may send the tick's one input; the fight begins next tick.
			stop.Stop(a)
			return a, before
		}
		// A write error surfaces on the read loop, which ends the session.
		_ = x.Fight(ctx, a, snap)
		return a, before
	}
	if x := r.reflex; x != nil && x.Tending(snap, r.cur != nil) {
		stop := r.preempt(dt)
		setActuatorSkill(a, "tend")
		r.mu.Unlock()
		if stop != nil {
			stop.Stop(a)
			return a, before
		}
		_ = x.Tend(ctx, a, snap)
		return a, before
	}
	if r.cur == nil {
		// A task judged against an inventory not yet sent fails for want of
		// tools the unit is carrying.
		if r.cur = r.dueCleanup(); r.cur == nil && !snap.InventoryPending {
			r.cur = r.nextQueued()
		}
		if r.cur == nil {
			x := r.reflex
			setActuatorSkill(a, "idle")
			r.mu.Unlock()
			if x != nil {
				_ = x.Idle(ctx, a)
			}
			return a, before
		}
		if r.reflex != nil {
			r.reflex.Cancel()
		}
		r.cur.State = Running
		r.cur.started = r.now()
		r.cur.base = have(r.self(), r.cur.item)
		r.cur.Updated = r.cur.started
		r.cur.Skill = r.cur.skills[0].Name()
		if r.cur.Template != haulTemplate {
			r.logEvent("task_started", r.cur)
		}
		r.notify(r.cur)
	}
	e := r.cur
	if r.now().Sub(e.started)-e.fought > r.timeout {
		r.abandon(e, Failed, "timed out")
		r.mu.Unlock()
		return a, before
	}
	sk := e.skills[e.idx]
	setActuatorSkill(a, sk.Name())
	needReady := !e.ready
	resume := e.resume
	r.mu.Unlock()

	var (
		st  skill.Status
		err error
	)
	// A unit taken off its task mid-jump lands it before the skill looks
	// around: the task stays resuming until then.
	if needReady && resume && skill.FlyOn(a) {
		return a, before
	}
	if rs, ok := sk.(skill.Resumer); needReady && resume && ok {
		rs.Resume()
		st, err = sk.Step(ctx, a)
	} else if needReady {
		err = sk.Ready(snap)
		st = skill.Failed
		if err == nil {
			st = skill.Running
			st, err = sk.Step(ctx, a)
		}
	} else {
		st, err = sk.Step(ctx, a)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != e {
		return a, before
	}
	e.ready, e.resume = true, false
	renamed := false
	if u, ok := sk.(interface{ Unloaded() (int, bool) }); ok {
		if left, done := u.Unloaded(); done {
			e.base = left
		}
		// Making room and the work after it are one step with two names.
		if name := sk.Name(); name != e.Skill {
			e.Skill, renamed = name, true
		}
	}
	progress := max(have(r.self(), e.item)-e.base, 0)
	if p, ok := sk.(skill.Progresser); ok {
		progress = p.Progress()
	}
	// Never past the target, and never back: depositing empties the inventory
	// the count was read from.
	if e.Qty > 0 {
		progress = min(progress, e.Qty)
	}
	progress = max(progress, e.Progress)
	changed := progress != e.Progress || renamed
	e.Progress = progress
	waiting := ""
	if w, ok := sk.(skill.Waiter); ok && st == skill.Running {
		waiting, _ = w.Waiting()
	}
	// With work queued behind it the wait does count, so that nobody has to
	// cancel a task for the next one to start.
	if waiting != "" && r.nextQueued() == nil {
		e.fought += dt
	}
	if waiting != e.Waiting {
		e.Waiting, changed = waiting, true
	}
	if sr, ok := sk.(skill.Seer); ok {
		if v, ok := sr.Seen(); ok && (e.Seen == nil || e.Seen.At != v.At || e.Seen.Chest != v.Chest) {
			e.Seen, changed = &v, true
		}
	}
	if br, ok := sk.(skill.BlockReporter); ok {
		if v, ok := br.Blocks(); ok && (e.Blocks == nil || !sameBlocks(*e.Blocks, v)) {
			e.Blocks, changed = &v, true
		}
	}
	if noteBuild(e, sk) {
		changed = true
	}
	e.Updated = r.now()
	if st == skill.Running && e.Template == haulTemplate && !e.startLogged && e.Updated.Sub(e.started) >= longHaul {
		e.startLogged = true
		r.logEvent("task_started", e)
	}
	if changed {
		r.notify(e)
	}
	// A dive short of its goal fails, and is as idle as one that is done.
	if sp, ok := sk.(skill.Spender); ok && st != skill.Running {
		e.Spent = e.Spent || sp.Spent()
		e.Stalled = e.Stalled || sp.Stalled()
	}
	// Only somebody emptying a bag or a chest changes this, so it is not tried
	// again at once.
	if errors.Is(err, skill.ErrInventoryFull) || errors.Is(err, skill.ErrChestFull) {
		e.Stalled = true
	}
	switch st {
	case skill.Failed:
		reason := "skill failed"
		if err != nil {
			reason = err.Error()
		}
		r.finish(e, Failed, reason)
	case skill.Done:
		e.idx++
		e.ready = false
		if e.idx == len(e.skills) {
			r.finish(e, Done, resultOf(sk))
			return a, before
		}
		e.Skill = e.skills[e.idx].Name()
		if !changed {
			r.notify(e)
		}
	}
	return a, before
}

// resultOf is the text a finished skill leaves on its task, such as a repair
// report.
func resultOf(sk skill.Skill) string {
	if rp, ok := sk.(skill.Reporter); ok {
		if text, ok := rp.Report(); ok {
			return text
		}
	}
	return ""
}

func setActuatorSkill(a skill.Actuator, name string) {
	if setter, ok := a.(interface{ SetSkill(string) }); ok {
		setter.SetSkill(name)
	}
}

// sameBlocks reports whether two observations say the same thing about a box.
func sameBlocks(a, b skill.Blocks) bool {
	return a.Min == b.Min && a.Size == b.Size && a.Cells == b.Cells && slices.Equal(a.Palette, b.Palette)
}

func have(s belief.Snapshot, item string) int {
	n := 0
	for _, it := range s.Inventory {
		if it.Name == item {
			n += it.Count
		}
	}
	return n
}

func (r *Runner) find(id string) *entry {
	for _, e := range r.entries {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func (r *Runner) nextQueued() *entry {
	for _, e := range r.entries {
		if e.State == Queued {
			return e
		}
	}
	return nil
}

// abandon ends a task that may be mid-skill by the caller's choice, leaving
// its cleanup to the stepping goroutine.
func (r *Runner) abandon(e *entry, state, reason string) {
	if r.cur == e && e.idx < len(e.skills) {
		if st, ok := e.skills[e.idx].(skill.Stopper); ok {
			r.pending = st
		}
	}
	r.finish(e, state, reason)
}

func (r *Runner) failCurrent(reason string) {
	if r.cur != nil {
		r.finish(r.cur, Failed, reason)
	}
}

// finish must be called with mu held.
func (r *Runner) finish(e *entry, state, reason string) {
	e.State, e.Reason, e.Updated = state, reason, r.now()
	e.Waiting = ""
	e.ReasonCode = ""
	if state == Failed {
		e.ReasonCode = ReasonCode(reason)
	}
	e.skills = nil
	if r.cur == e {
		r.cur = nil
		// A death or a lost session says nothing about whether the blocks can
		// be reached, and a few restarts would otherwise give them up.
		interrupted := reason == reasonDied || reason == reasonSessionEnded
		if e.Template == removeScaffoldTemplate {
			switch {
			case reason == reasonDied:
				if r.cleanupDeaths++; r.cleanupDeaths >= deathsPerFailure {
					r.cleanupDeaths, interrupted = 0, false
				}
			case reason != reasonSessionEnded:
				// However else it ended, what killed the unit before did not
				// stop this one.
				r.cleanupDeaths = 0
			}
			if state != Done && !interrupted && r.uncleaned != nil {
				r.uncleaned()
			}
		}
	}
	metricTasksFinished.WithLabelValues(e.Template, metricOutcome(e.Template, state, e.Progress)).Inc()
	if e.ReasonCode != "" {
		metricTaskFailures.WithLabelValues(e.Template, e.ReasonCode).Inc()
	}
	r.logEvent("task_finished", e)
	r.notify(e)
	if r.outcome != nil {
		r.outcome(state, e.ReasonCode)
	}
	finished := 0
	for _, x := range r.entries {
		if x.State != Queued && x.State != Running {
			finished++
		}
	}
	for i := 0; finished > MaxFinished && i < len(r.entries); {
		if s := r.entries[i].State; s != Queued && s != Running {
			r.entries = append(r.entries[:i], r.entries[i+1:]...)
			finished--
			continue
		}
		i++
	}
}

// logEvent writes only identifiers and state: the request holds coordinates.
func (r *Runner) logEvent(event string, e *entry) {
	f := map[string]any{"id": logSafe(e.ID), "template": logSafe(e.Template), "state": e.State}
	if e.Reason != "" {
		f["reason"] = logSafe(e.Reason)
	}
	if e.ReasonCode != "" {
		f["reason_code"] = e.ReasonCode
	}
	if e.Spent {
		f["spent"] = true
	}
	if e.Stalled {
		f["stalled"] = true
	}
	// The finish line is all a routine haul leaves, so it says what moved and
	// what the last chest closed held.
	if event == "task_finished" && e.Template == haulTemplate {
		f["moved"] = e.Progress
		if e.Seen != nil {
			f["last_chest"] = e.Seen.Items
		}
	}
	if id := sessionid.Current(); id != "" {
		f["session_id"] = id
	}
	r.log.Info(event, f)
}

// logSafe strips line breaks from request-supplied text so it cannot forge
// extra log records.
func logSafe(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}
