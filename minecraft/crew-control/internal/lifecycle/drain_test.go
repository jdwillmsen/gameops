package lifecycle

import (
	"slices"
	"testing"
	"time"
)

type drainRig struct {
	t       *testing.T
	tr      *Tracker
	changes []Change
	now     time.Time
}

func newDrainRig(t *testing.T) *drainRig {
	r := &drainRig{t: t, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	r.tr = r.tracker(nil)
	r.hello(PhaseReady)
	r.want(Ready, SignalOff)
	return r
}

var drainUnit = Unit{ID: "u1", Name: "U1", World: "w"}

func (r *drainRig) tracker(latest []Change) *Tracker {
	tr := New(func(c Change) { r.changes = append(r.changes, c) })
	tr.Restore(latest, r.now)
	tr.Tick(r.now, []Unit{drainUnit}, true, nil)
	return tr
}

// restart is a new process reading only the latest stored change, through the
// event it is stored as.
func (r *drainRig) restart() {
	r.t.Helper()
	c, ok := changeOf(Event(r.changes[len(r.changes)-1]))
	if !ok {
		r.t.Fatal("stored change does not read back")
	}
	r.tr = r.tracker([]Change{c})
}

func (r *drainRig) hello(p Phase) {
	r.t.Helper()
	if _, err := r.tr.Hello("u1", "s1", p, "", Facts{}, r.now); err != nil {
		r.t.Fatal(err)
	}
}

func (r *drainRig) beat(p Phase) { r.tr.Beat("u1", "s1", p, "", r.now) }

func (r *drainRig) tick(after time.Duration) {
	r.now = r.now.Add(after)
	r.tr.Tick(r.now, []Unit{drainUnit}, true, nil)
}

func (r *drainRig) want(state State, signal string) {
	r.t.Helper()
	rec, _ := r.tr.Get("u1")
	if rec.State != state || r.tr.Signal("u1") != signal {
		r.t.Fatalf("state %s signal %s, want %s %s", rec.State, r.tr.Signal("u1"), state, signal)
	}
}

func (r *drainRig) ok(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *drainRig) offboard() {
	r.t.Helper()
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Offboard("u1", r.now))
	r.want(Offboarding, SignalDrain)
}

func (r *drainRig) fail(task string) {
	r.t.Helper()
	r.ok(r.tr.ReturnQueued("u1", task, r.now))
	r.ok(r.tr.ReturnFinished("u1", task, false, "chest is full", r.now))
}

func TestNothingIsSaidBeforeHistoryIsRead(t *testing.T) {
	if got := New(nil).Signal("u1"); got != SignalUnknown {
		t.Fatalf("signal %q", got)
	}
}

func TestDrainReturnLeavePark(t *testing.T) {
	r := newDrainRig(t)
	r.offboard()
	r.restart()
	r.want(Offboarding, SignalDrain)

	// A parked claim before the items are accounted for is not believed.
	r.beat(PhaseParked)
	if rec, _ := r.tr.Get("u1"); rec.Parked {
		t.Fatal("parked with items")
	}

	r.ok(r.tr.ReturnQueued("u1", "t1", r.now))
	r.restart()
	if rec, _ := r.tr.Get("u1"); rec.Draining().Task != "t1" {
		t.Fatal("queued return forgotten")
	}
	r.ok(r.tr.ReturnFinished("u1", "t1", true, "", r.now))
	r.want(Offboarding, SignalLeave)
	r.hello(PhaseReady)
	r.beat(PhaseParked)
	r.restart()
	r.want(Offboarding, SignalLeave)
	if rec, _ := r.tr.Get("u1"); !rec.Parked {
		t.Fatal("park forgotten")
	}
	r.tick(time.Hour)
	r.want(Offboarding, SignalLeave)

	// Scaled away, then removed from the declaration.
	stopped := drainUnit
	stopped.Stopped = true
	r.tr.Tick(r.now, []Unit{stopped}, true, nil)
	r.want(Offboarding, SignalLeave)
	r.tr.Tick(r.now, nil, true, nil)
	r.want(Retired, SignalLeave)
}

func TestSecondFailedReturnWaitsForAnOperator(t *testing.T) {
	r := newDrainRig(t)
	r.offboard()
	r.fail("t1")
	// Hearing of the same task again is not a second attempt.
	r.ok(r.tr.ReturnFinished("u1", "t1", false, "again", r.now))
	r.want(Offboarding, SignalDrain)
	r.restart()
	r.fail("t2")
	r.want(Failed, SignalDrain)
	r.beat(PhaseReady)
	r.tick(time.Hour)
	r.restart()
	r.want(Failed, SignalDrain)

	r.ok(r.tr.Retry("u1", r.now))
	r.want(Offboarding, SignalDrain)
	r.fail("t3")
	r.fail("t4")
	r.ok(r.tr.AbandonReturn("u1", "op", "", r.now))
	r.ok(r.tr.AbandonReturn("u1", "op", "", r.now))
	r.want(Offboarding, SignalLeave)
	r.restart()
	r.want(Offboarding, SignalLeave)
}

func TestALostDrainingUnitComesBackDraining(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Drain("u1", "other", r.now))
	r.tick(LostAfter + time.Second)
	r.want(Failed, SignalDrain)
	r.restart()
	r.beat(PhaseReady)
	r.hello(PhaseReady)
	r.want(Draining, SignalDrain)

	r.offboard()
	r.tick(LostAfter + time.Second)
	r.want(Failed, SignalDrain)
	r.hello(PhaseReady)
	r.want(Offboarding, SignalDrain)
}

func (r *drainRig) park() {
	r.t.Helper()
	r.offboard()
	r.ok(r.tr.ReturnQueued("u1", "t1", r.now))
	r.ok(r.tr.ReturnFinished("u1", "t1", true, "", r.now))
	r.beat(PhaseParked)
	if rec, _ := r.tr.Get("u1"); !rec.Parked {
		r.t.Fatal("not parked")
	}
}

func TestUnpark(t *testing.T) {
	r := newDrainRig(t)
	r.park()
	r.want(Offboarding, SignalLeave)
	r.ok(r.tr.Unpark("u1", r.now))
	r.want(Provisioning, SignalOff)
	if rec, _ := r.tr.Get("u1"); rec.Parked || rec.Draining() != nil {
		t.Fatalf("still parked or draining: parked=%v drain=%+v", rec.Parked, rec.Draining())
	}
	// Asking again changes nothing.
	r.ok(r.tr.Unpark("u1", r.now))
	r.want(Provisioning, SignalOff)

	r.restart()
	r.want(Provisioning, SignalOff)
	if rec, _ := r.tr.Get("u1"); rec.Parked || rec.Draining() != nil {
		t.Fatal("restart put the drain back")
	}
	r.beat(PhaseParked)
	r.want(Provisioning, SignalOff)
	r.beat(PhaseJoining)
	r.want(Joining, SignalOff)
	r.beat(PhaseKitting)
	r.want(Kitting, SignalOff)
	r.beat(PhaseReady)
	r.want(Ready, SignalOff)
	r.restart()
	r.want(Ready, SignalOff)
}

func TestUnparkIsRefusedWhenTheUnitIsNotParked(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	if err := r.tr.Unpark("u1", r.now); err != ErrNotParked {
		t.Fatalf("draining: %v", err)
	}
	r.want(Draining, SignalDrain)

	r.ok(r.tr.Offboard("u1", r.now))
	if err := r.tr.Unpark("u1", r.now); err != ErrNotParked {
		t.Fatalf("offboarding: %v", err)
	}
	r.want(Offboarding, SignalDrain)
}

func TestUnparkIsRefusedWhenTheReturnWasGivenUpOn(t *testing.T) {
	r := newDrainRig(t)
	r.offboard()
	r.fail("t1")
	r.fail("t2")
	r.ok(r.tr.AbandonReturn("u1", "op", "1 stone", r.now))
	r.beat(PhaseParked)
	if rec, _ := r.tr.Get("u1"); !rec.Parked {
		t.Fatal("not parked")
	}
	if err := r.tr.Unpark("u1", r.now); err != ErrReturnAbandoned {
		t.Fatalf("abandoned: %v", err)
	}
	r.want(Offboarding, SignalLeave)
	if rec, _ := r.tr.Get("u1"); !rec.Parked || rec.Draining() == nil {
		t.Fatal("abandoned park was cleared")
	}
}

func TestUnparkIsRefusedWhenTheUnitIsRetired(t *testing.T) {
	r := newDrainRig(t)
	r.park()
	r.tr.Tick(r.now, nil, true, nil)
	r.want(Retired, SignalLeave)
	if err := r.tr.Unpark("u1", r.now); err != ErrRetired {
		t.Fatalf("retired: %v", err)
	}
	r.want(Retired, SignalLeave)
}

func TestUndrain(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Undrain("u1", r.now))
	r.want(Ready, SignalOff)
	r.restart()
	r.want(Ready, SignalOff)

	r.offboard()
	if err := r.tr.Undrain("u1", r.now); err != ErrOffboarding {
		t.Fatalf("undrain while offboarding: %v", err)
	}
}

func TestAStalledDrainWaitsForAnOperator(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Stall("u1", "task still running", r.now))
	r.want(Failed, SignalDrain)
	r.restart()
	r.hello(PhaseReady)
	r.tick(time.Hour)
	r.want(Failed, SignalDrain)
	if rec, _ := r.tr.Get("u1"); rec.Draining().Stuck != "task still running" {
		t.Fatal("why is forgotten")
	}
	r.ok(r.tr.Retry("u1", r.now))
	r.want(Draining, SignalDrain)

	// Stalling a unit already failed for silence holds it too.
	r.tick(LostAfter + time.Second)
	r.ok(r.tr.Stall("u1", "not heard", r.now))
	r.restart()
	r.beat(PhaseReady)
	r.tick(time.Hour)
	r.want(Failed, SignalDrain)
	r.ok(r.tr.AbandonReturn("u1", "op", "", r.now))
	r.want(Offboarding, SignalLeave)

	r = newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Stall("u1", "why", r.now))
	r.ok(r.tr.Undrain("u1", r.now))
	r.want(Provisioning, SignalOff)
	r.beat(PhaseReady)
	r.want(Ready, SignalOff)
}

// A claim cut from the hello would leave the unit never asked to drain.
func TestEveryRoleKeepsTheDrainClaim(t *testing.T) {
	roles := []string{""}
	for role := range roleCapabilities {
		roles = append(roles, role)
	}
	for _, role := range roles {
		if !slices.Contains(allowed(role, []string{CapabilityDrain}), CapabilityDrain) {
			t.Errorf("role %q loses the drain claim", role)
		}
	}
}

// An older image says no hello and only stands in the world, which must not
// take a unit back from the operator.
func TestAStuckDrainStaysStuckForAUnitThatOnlyStandsInTheWorld(t *testing.T) {
	r := newDrainRig(t)
	c, ok := changeOf(Event(r.changes[len(r.changes)-1]))
	if !ok {
		t.Fatal("stored change does not read back")
	}
	c.Hello = false
	r.tr = r.tracker([]Change{c})
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Stall("u1", "out of time", r.now))
	before := len(r.changes)
	for range 100 {
		r.now = r.now.Add(5 * time.Second)
		r.tr.Tick(r.now, []Unit{drainUnit}, true, map[string]Reading{"u1": {Reached: true, InWorld: true}})
	}
	r.want(Failed, SignalDrain)
	if n := len(r.changes) - before; n != 0 {
		t.Errorf("%d changes recorded", n)
	}
}

func TestAnUndrainedUnitThatIsRetriedDoesNotGoBackToDraining(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.tick(LostAfter + time.Second)
	r.ok(r.tr.Undrain("u1", r.now))
	r.ok(r.tr.Retry("u1", r.now))
	r.want(Provisioning, SignalOff)
}

func TestAStuckDrainRaisesTheAlertAtOnce(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Stall("u1", "out of time", r.now))
	if rec, _ := r.tr.Get("u1"); !rec.Exhausted() {
		t.Error("not exhausted")
	}
}

func TestOnlyAStuckDrainCanBeAbandoned(t *testing.T) {
	r := newDrainRig(t)
	r.offboard()
	if err := r.tr.AbandonReturn("u1", "op", "", r.now); err == nil {
		t.Error("abandoned a drain that is not stuck")
	}
}

func TestARetryGivesADrainItsTimeAgain(t *testing.T) {
	r := newDrainRig(t)
	r.ok(r.tr.Drain("u1", "op", r.now))
	r.ok(r.tr.Stall("u1", "out of time", r.now))
	r.now = r.now.Add(time.Hour)
	r.ok(r.tr.Retry("u1", r.now))
	if rec, _ := r.tr.Get("u1"); !rec.Draining().At.Equal(r.now) {
		t.Errorf("drain dated %v, want %v", rec.Draining().At, r.now)
	}
}

// Where a failed unit was tried from comes back from its history.
func TestARestartKeepsWhereAStuckDrainStood(t *testing.T) {
	r := newDrainRig(t)
	r.offboard()
	r.ok(r.tr.Stall("u1", "out of time", r.now))
	r.restart()
	r.ok(r.tr.Retry("u1", r.now))
	r.want(Offboarding, SignalDrain)
}
