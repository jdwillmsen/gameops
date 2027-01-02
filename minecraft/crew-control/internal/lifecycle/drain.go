package lifecycle

import (
	"errors"
	"slices"
	"time"
)

// Why a unit is being taken out of service, or stuck on the way.
const (
	ReasonOperatorDrain    = "operator_drain"
	ReasonDeclaredRetire   = "declared_retire"
	ReasonOperatorUndrain  = "operator_undrain"
	ReasonOperatorUnpark   = "operator_unpark"
	ReasonReturnIncomplete = "return_incomplete"
	ReasonReturnAbandoned  = "return_abandoned"
	ReasonDrainTimeout     = "drain_timeout"
)

// CapabilityDrain is claimed by a build that understands being drained. One
// without it would go on working, so it is not asked.
const CapabilityDrain = "drain"

// Capable reports a capability the unit's hello claimed.
func (r Record) Capable(c string) bool {
	return r.facts != nil && slices.Contains(r.facts.Capabilities, c)
}

// ReturnAttempts is how often a return is tried before an operator decides.
const ReturnAttempts = 2

// Held reports a failure only an operator ends: nothing retries it.
func heldReason(reason string) bool {
	return reason == ReasonReturnIncomplete || reason == ReasonDrainTimeout
}

// What a unit is told on every poll. SignalUnknown leaves it as it was, for
// while the history that says which units are draining has not been read.
const (
	SignalOff     = "off"
	SignalDrain   = "drain"
	SignalLeave   = "leave"
	SignalUnknown = "unknown"
)

// Drain is the standing request to take a unit out of service. It outlives the
// state: a unit that is lost and heard again is still draining.
type Drain struct {
	Reason string    `json:"reason"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
	// Offboarding says the unit's work has ended and its items are being, or
	// have been, returned. From here it cannot be undrained.
	Offboarding bool `json:"offboarding,omitempty"`
	// Task is the return queued and not yet finished, Tries those that failed.
	Task  string `json:"task,omitempty"`
	Tries int    `json:"tries,omitempty"`
	// Returned says the unit reported an empty inventory, AbandonedBy who
	// gave up on getting it there.
	Returned    bool   `json:"returned,omitempty"`
	AbandonedBy string `json:"abandoned_by,omitempty"`
	// Left is what the unit still had when the return was given up on.
	Left string `json:"left,omitempty"`
	// LastReturn is what the last failed return said, and Stuck what the
	// drain was waiting on when it ran out of time.
	LastReturn string `json:"last_return,omitempty"`
	Stuck      string `json:"stuck,omitempty"`
}

// emptied says nothing more will be taken off the unit, so it may leave.
func (d *Drain) emptied() bool { return d.Returned || d.AbandonedBy != "" }

var (
	ErrOffboarding     = errors.New("offboarding has started")
	ErrNotDraining     = errors.New("unit is not being offboarded")
	ErrNotFailed       = errors.New("unit has not failed")
	ErrAwaitsReturn    = errors.New("unit's drain is not stuck")
	ErrNotParked       = errors.New("unit is not parked")
	ErrRetired         = errors.New("unit is retired")
	ErrReturnAbandoned = errors.New("the return was given up on")
	ErrItemsHeld       = errors.New("the unit still holds items that were to be returned")
)

// Signal is what to tell a unit about draining.
func (t *Tracker) Signal(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		return SignalUnknown
	}
	r, ok := t.recs[id]
	switch {
	case !ok || r.drain == nil:
		return SignalOff
	case r.drain.Offboarding && r.drain.emptied():
		return SignalLeave
	}
	return SignalDrain
}

// Drain asks for a unit to be taken out of service. Asking again changes
// nothing. The caller has already checked that the unit's build understands it.
func (t *Tracker) Drain(id, by string, now time.Time) error {
	return t.startDrain(id, by, ReasonOperatorDrain, now)
}

// DrainDeclared is Drain for a unit the declaration marked retire. Asking
// again changes nothing, as an operator's drain does.
func (t *Tracker) DrainDeclared(id string, now time.Time) error {
	return t.startDrain(id, "declaration", ReasonDeclaredRetire, now)
}

func (t *Tracker) startDrain(id, by, reason string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain != nil {
		return nil
	}
	r.drain = &Drain{Reason: reason, By: by, At: now}
	if !t.move(r, Draining, reason, now) {
		t.save(r, now)
	}
	return nil
}

// Undrain puts a unit back into service, until offboarding has started.
func (t *Tracker) Undrain(id string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	switch {
	case r.drain == nil:
		return nil
	case r.drain.Offboarding:
		return ErrOffboarding
	}
	r.drain = nil
	if r.State == Failed && heldReason(r.Reason) {
		t.move(r, Provisioning, ReasonOperatorUndrain, now)
		return nil
	}
	if r.State != Draining {
		t.save(r, now)
		return nil
	}
	// A unit that reports for itself and had not got to ready goes the rest of
	// the way by its own reports.
	to := Ready
	if r.Hello && r.phase != PhaseReady {
		to = Provisioning
	}
	t.move(r, to, ReasonOperatorUndrain, now)
	return nil
}

// Unpark puts a parked unit back into service. Asking again after that
// changes nothing. The drain is dropped so the unit is not sent to return
// items a second time, and it comes back through the start states by its
// own reports.
func (t *Tracker) Unpark(id string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		return ErrNotReady
	}
	r, ok := t.recs[id]
	if !ok {
		return ErrNotReady
	}
	switch {
	case r.State == Retired:
		return ErrRetired
	case !r.Parked && r.drain == nil:
		return nil
	case !r.Parked:
		return ErrNotParked
	case r.drain != nil && r.drain.AbandonedBy != "":
		return ErrReturnAbandoned
	case r.drain != nil && !r.drain.Returned:
		return ErrItemsHeld
	}
	held := r.drain
	r.drain = nil
	if !t.move(r, Provisioning, ReasonOperatorUnpark, now) {
		r.drain = held
		return ErrNotParked
	}
	return nil
}

// Offboard records that a draining unit's work has ended, so its items are
// next.
func (t *Tracker) Offboard(id string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain == nil || r.State != Draining {
		if r.drain != nil && r.drain.Offboarding {
			return nil
		}
		return ErrNotDraining
	}
	r.drain.Offboarding = true
	t.move(r, Offboarding, r.drain.Reason, now)
	return nil
}

// ReturnQueued records the task that is to empty the unit, so a restart waits
// for it instead of queueing another.
func (t *Tracker) ReturnQueued(id, task string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain == nil || r.State != Offboarding || r.drain.emptied() {
		return ErrNotDraining
	}
	if r.drain.Task != task {
		r.drain.Task = task
		t.save(r, now)
	}
	return nil
}

// ReturnFinished records how the queued return went. emptied needs both the
// task to have ended done and the unit's own report to show nothing. Only the
// queued task counts, so hearing of it twice is one attempt.
func (t *Tracker) ReturnFinished(id, task string, emptied bool, why string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain == nil || r.State != Offboarding || r.drain.Task != task || task == "" {
		return nil
	}
	r.drain.Task = ""
	if emptied {
		r.drain.Returned, r.drain.LastReturn = true, ""
	} else {
		r.drain.Tries++
		r.drain.LastReturn = why
		if r.drain.Tries >= ReturnAttempts {
			t.move(r, Failed, ReasonReturnIncomplete, now)
			return nil
		}
	}
	t.save(r, now)
	return nil
}

// Unreturned takes back that a unit is empty, which one that has picked
// something up since is not. It spends an attempt, so pickups cannot keep a
// drain going for ever.
func (t *Tracker) Unreturned(id, why string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	d := r.drain
	if d == nil || r.State != Offboarding || !d.Returned || d.AbandonedBy != "" {
		return nil
	}
	// A parked unit that came back into the world is not ready to remove.
	r.Parked = false
	d.Returned, d.LastReturn = false, why
	d.Tries++
	if d.Tries >= ReturnAttempts {
		t.move(r, Failed, ReasonReturnIncomplete, now)
		return nil
	}
	t.save(r, now)
	return nil
}

// Retry starts a failed unit's step again, with its attempts to spend afresh.
func (t *Tracker) Retry(id string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.State != Failed {
		return ErrNotFailed
	}
	r.attempts = 0
	to := r.retryTo()
	if r.drain != nil {
		r.drain.Tries, r.drain.Task, r.drain.Stuck, r.drain.At = 0, "", "", now
	}
	t.move(r, to, ReasonRetry, now)
	return nil
}

// AbandonReturn lets a unit leave with what it could not return, which it
// keeps. Who gave up is recorded.
func (t *Tracker) AbandonReturn(id, by, left string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain != nil && r.drain.AbandonedBy != "" {
		return nil
	}
	if r.drain == nil || r.State != Failed || !heldReason(r.Reason) {
		return ErrAwaitsReturn
	}
	// The unit keeps what it has, so there is nothing left to do but leave.
	r.drain.AbandonedBy, r.drain.Left, r.drain.Task, r.drain.Stuck = by, left, "", ""
	r.drain.Offboarding, r.drain.At = true, now
	t.move(r, Offboarding, ReasonReturnAbandoned, now)
	return nil
}

// Stall gives up on a drain that has run too long, leaving it for an operator
// with why it was waiting. A unit the declaration has stopped is left alone.
func (t *Tracker) Stall(id, why string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return err
	}
	if r.drain == nil || r.Parked || !r.stoppedAt.IsZero() || r.State == Failed && heldReason(r.Reason) {
		return nil
	}
	r.drain.Stuck = why
	if !t.move(r, Failed, ReasonDrainTimeout, now) {
		// Already failed for something that would have been retried.
		r.Reason = ReasonDrainTimeout
		t.save(r, now)
	}
	return nil
}
