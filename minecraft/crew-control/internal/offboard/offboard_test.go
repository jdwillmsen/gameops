package offboard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

type rig struct {
	t       *testing.T
	store   *work.Memory
	latest  lifecycle.Change
	c       *Controller
	now     time.Time
	holding Holding
}

var unit = lifecycle.Unit{ID: "u1", Name: "U1", World: "w"}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, store: work.NewMemory(), now: time.Now()}
	r.restart()
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "", lifecycle.Facts{}, r.now); err != nil {
		t.Fatal(err)
	}
	return r
}

// restart is a new controller and tracker over the same queue and history.
func (r *rig) restart() {
	tr := lifecycle.New(func(c lifecycle.Change) { r.latest = c })
	var history []lifecycle.Change
	if r.latest.Unit != "" {
		history = []lifecycle.Change{r.latest}
	}
	tr.Restore(history, r.now)
	tr.Tick(r.now, []lifecycle.Unit{unit}, true, nil)
	r.c = &Controller{Tracker: tr, Work: r.store,
		Chests:  func(context.Context, string) ([]Chest, error) { return []Chest{{1, 2, 3}}, nil },
		Holding: func(string) (Holding, bool) { return r.holding, true },
	}
}

func (r *rig) step() {
	r.t.Helper()
	r.now = r.now.Add(time.Second)
	if err := r.c.Step(context.Background(), r.now); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) queue(body string) work.Item {
	r.t.Helper()
	it, err := r.store.Enqueue(context.Background(), "u1", work.KindTask, json.RawMessage(body), "op")
	if err != nil {
		r.t.Fatal(err)
	}
	return it
}

func (r *rig) take() work.Item {
	r.t.Helper()
	it, ok, _, err := r.store.Next(context.Background(), "u1", "", time.Now())
	if err != nil || !ok {
		r.t.Fatalf("nothing to take: %v", err)
	}
	return it
}

func (r *rig) report(it work.Item, state string) {
	r.t.Helper()
	if _, err := r.store.Apply(context.Background(), "u1", it.ID, state, 0, ""); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) state() (lifecycle.State, string) {
	rec, _ := r.c.Tracker.Get("u1")
	return rec.State, r.c.Tracker.Signal("u1")
}

func (r *rig) want(s lifecycle.State, signal string) {
	r.t.Helper()
	if got, sig := r.state(); got != s || sig != signal {
		r.t.Fatalf("state %s signal %s, want %s %s", got, sig, s, signal)
	}
}

func (r *rig) drain() {
	r.t.Helper()
	if err := r.c.Tracker.Drain("u1", "op", r.now); err != nil {
		r.t.Fatal(err)
	}
}

// returnRun takes the queued return, ends it and gives the report that follows.
func (r *rig) returnRun(state string, empty bool) {
	r.t.Helper()
	r.step()
	it := r.take()
	// The shape the unit's template parser takes.
	if got := string(it.Body); got != `{"template":"return_inventory","chests":[{"x":1,"y":2,"z":3}]}` {
		r.t.Fatalf("took %s", got)
	}
	r.report(it, state)
	// A report from before the task ended proves nothing.
	r.holding = Holding{At: r.now, Known: true, Empty: true}
	r.step()
	r.step()
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
	r.holding = Holding{At: r.now.Add(time.Second), Known: true, Empty: empty}
	r.step()
}

func TestDrainFinishesTheTaskThenReturns(t *testing.T) {
	r := newRig(t)
	running := r.queue(`{"template":"goto"}`)
	r.take()
	queued := r.queue(`{"template":"haul"}`)
	r.drain()
	r.step()
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	if it, _ := r.store.Get(context.Background(), queued.ID); it.State != work.Cancelled {
		t.Fatalf("queued task is %s", it.State)
	}
	r.report(running, work.Done)
	r.step()
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)

	r.step()
	r.restart()
	r.step()
	if open, _ := r.store.Open(context.Background(), "u1"); len(open) != 1 {
		t.Fatalf("open = %d, want one return", len(open))
	}
	r.returnRun(work.Done, true)
	r.want(lifecycle.Offboarding, lifecycle.SignalLeave)
}

func TestALongTaskIsCancelled(t *testing.T) {
	r := newRig(t)
	r.queue(`{"template":"goto"}`)
	r.take()
	r.drain()
	r.now = r.now.Add(DrainTimeout)
	r.step()
	if it := r.take(); it.Kind != work.KindCommand {
		t.Fatalf("took %s, want the cancel", it.Body)
	}
}

func TestTwoReturnsThatLeaveItemsAskAnOperator(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Failed, false)
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
	// Done on the unit's word, with items still reported, is no return.
	r.returnRun(work.Done, false)
	r.want(lifecycle.Failed, lifecycle.SignalDrain)
	r.step()
	if open, _ := r.store.Open(context.Background(), "u1"); len(open) != 0 {
		t.Fatalf("open = %d after giving up", len(open))
	}
}

func TestAQueuedJobStepIsLeftToTheScheduler(t *testing.T) {
	r := newRig(t)
	it, err := r.store.EnqueueStep(context.Background(), "u1", json.RawMessage(`{"template":"haul"}`), "op", uuid.New(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	r.drain()
	r.step()
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	if _, ok, err := r.store.CancelQueued(context.Background(), "u1", it.ID, "moved"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	r.step()
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
}

// A unit that never ends its task, as a warrior in a fight that goes on, must
// not leave the drain open for ever.
func TestADrainAlwaysEnds(t *testing.T) {
	r := newRig(t)
	r.queue(`{"template":"goto"}`)
	r.take()
	r.drain()
	r.step()
	r.now = r.now.Add(DrainLimit)
	r.step()
	r.want(lifecycle.Failed, lifecycle.SignalDrain)
	rec, _ := r.c.Tracker.Get("u1")
	if rec.Draining().Stuck == "" {
		t.Fatal("no reason shown")
	}
}

func TestAUnitThatPicksSomethingUpIsNotSentAway(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Done, true)
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s, want leave", got)
	}
	r.holding = Holding{At: r.now.Add(2 * time.Second), Known: true}
	if got := r.c.Signal("u1"); got != lifecycle.SignalDrain {
		t.Fatalf("signal %s with items again, want drain", got)
	}
	r.returnRun(work.Done, true)
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s, want leave", got)
	}
	r.holding = Holding{At: r.now.Add(2 * time.Second), Known: true}
	r.c.Signal("u1")
	r.want(lifecycle.Failed, lifecycle.SignalDrain)
}

func TestAUnitLeavesOnlyOnAFreshEmptyReport(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Done, true)
	for name, h := range map[string]Holding{
		"unknown": {At: time.Now()},
		"stale":   {At: time.Now().Add(-2 * reportFresh), Known: true, Empty: true},
	} {
		r.holding = h
		if got := r.c.Signal("u1"); got != lifecycle.SignalDrain {
			t.Fatalf("signal %s on an %s report, want drain", got, name)
		}
	}
	r.holding = Holding{At: time.Now(), Known: true, Empty: true}
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s, want leave", got)
	}
	// Gone, it reports nothing, and is not called back for that.
	r.holding = Holding{}
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s once gone, want leave", got)
	}
}

func TestAUnitSentBackNeedsAFreshReportToLeaveAgain(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Done, true)
	r.want(lifecycle.Offboarding, lifecycle.SignalLeave)
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s, want leave", got)
	}
	r.holding = Holding{At: r.now.Add(2 * time.Second), Known: true}
	r.c.Signal("u1")
	r.returnRun(work.Done, true)
	for name, h := range map[string]Holding{
		"unknown": {At: time.Now()},
		"stale":   {At: time.Now().Add(-2 * reportFresh), Known: true, Empty: true},
	} {
		r.holding = h
		if got := r.c.Signal("u1"); got != lifecycle.SignalDrain {
			t.Errorf("signal %s on an %s report, want drain", got, name)
		}
	}
}

func TestAnAbandonedReturnLetsTheUnitLeaveWithItsItems(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	for range lifecycle.ReturnAttempts {
		r.returnRun(work.Failed, false)
	}
	r.want(lifecycle.Failed, lifecycle.SignalDrain)
	if err := r.c.Tracker.AbandonReturn("u1", "op", "cobblestone", r.now); err != nil {
		t.Fatal(err)
	}
	r.holding = Holding{At: time.Now(), Known: true, Items: "5 cobblestone"}
	if got := r.c.Signal("u1"); got != lifecycle.SignalLeave {
		t.Fatalf("signal %s, want leave", got)
	}
}

// commands counts the cancels waiting for the unit.
func (r *rig) commands() (n int) {
	r.t.Helper()
	open, err := r.store.Open(context.Background(), "u1")
	if err != nil {
		r.t.Fatal(err)
	}
	for _, it := range open {
		if it.Kind == work.KindCommand {
			n++
		}
	}
	return n
}

func TestASilentUnitIsAskedOnceToCancel(t *testing.T) {
	r := newRig(t)
	r.queue(`{"template":"goto"}`)
	r.take()
	r.drain()
	r.now = r.now.Add(DrainTimeout)
	for range 20 {
		r.step()
	}
	if n := r.commands(); n != 1 {
		t.Fatalf("%d cancels, want 1", n)
	}
}

func TestADrainOutOfTimeEndsItsWork(t *testing.T) {
	r := newRig(t)
	r.queue(`{"template":"goto"}`)
	r.take()
	r.drain()
	r.now = r.now.Add(DrainLimit)
	for range 20 {
		r.step()
	}
	if n := r.commands(); n != 1 {
		t.Fatalf("%d cancels, want 1", n)
	}
}

// A unit scaled away cannot be marked stuck, and must not be asked for ever.
func TestAStoppedUnitIsAskedOnceToCancel(t *testing.T) {
	r := newRig(t)
	r.queue(`{"template":"goto"}`)
	r.take()
	r.drain()
	stopped := unit
	stopped.Stopped = true
	r.c.Tracker.Tick(r.now, []lifecycle.Unit{stopped}, true, nil)
	r.now = r.now.Add(DrainLimit)
	for range 20 {
		r.step()
	}
	if rec, _ := r.c.Tracker.Get("u1"); rec.State == lifecycle.Failed {
		t.Error("a stopped unit was marked stuck")
	}
	if n := r.commands(); n != 1 {
		t.Fatalf("%d cancels, want 1", n)
	}
}

func TestATaskHandedOutDuringOffboardingIsTimedOut(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.queue(`{"template":"goto"}`)
	r.take()
	r.now = r.now.Add(DrainTimeout)
	r.step()
	if n := r.commands(); n != 1 {
		t.Fatalf("%d cancels, want 1", n)
	}
}

func TestAReturnAlreadyQueuedIsAdopted(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.queue(`{"template":"return_inventory","chests":[{"x":1,"y":2,"z":3}]}`)
	r.step()
	r.step()
	if open, _ := r.store.Open(context.Background(), "u1"); len(open) != 1 {
		t.Fatalf("open = %d, want the one return", len(open))
	}
}

func TestAnUnknownInventoryProvesNothing(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.step()
	it := r.take()
	r.report(it, work.Done)
	r.step()
	r.holding = Holding{At: r.now.Add(time.Second), Empty: true}
	r.step()
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
}

func TestAParkedUnitFoundHoldingItemsIsNotReadyToRemove(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Done, true)
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	if rec, _ := r.c.Tracker.Get("u1"); !rec.Parked {
		t.Fatal("not parked")
	}
	r.holding = Holding{At: r.now, Known: true}
	r.step()
	if rec, _ := r.c.Tracker.Get("u1"); rec.Parked {
		t.Error("still ready to remove with items")
	}
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
}

// The inventory report cannot see what a craft left in a table's grid, so a
// return that failed has not emptied the unit however empty it reports being.
func TestAFailedReturnIsNotEmptiedByAnEmptyReport(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	r.returnRun(work.Failed, true)
	r.want(lifecycle.Offboarding, lifecycle.SignalDrain)
	r.returnRun(work.Failed, true)
	r.want(lifecycle.Failed, lifecycle.SignalDrain)
	rec, _ := r.c.Tracker.Get("u1")
	if d := rec.Draining(); d.Returned || d.LastReturn == "" {
		t.Errorf("returned %v, last return %q", d.Returned, d.LastReturn)
	}
}

// What a drain was found waiting on belongs to the state it was found in: a
// retried one is no longer waiting on having failed, before the next step.
func TestARetriedDrainDropsWhatItWasWaitingOn(t *testing.T) {
	r := newRig(t)
	r.drain()
	r.step()
	for range lifecycle.ReturnAttempts {
		r.returnRun(work.Failed, false)
	}
	r.step()
	if got := r.c.Waiting("u1"); !strings.Contains(got, "has failed") {
		t.Fatalf("waiting before the retry = %q", got)
	}
	if err := r.c.Tracker.Retry("u1", r.now); err != nil {
		t.Fatal(err)
	}
	if got := r.c.Waiting("u1"); got != "" {
		t.Errorf("waiting after the retry = %q", got)
	}
}
