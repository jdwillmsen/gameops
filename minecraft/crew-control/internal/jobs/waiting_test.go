package jobs

import (
	"context"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// waitingRig is a rig whose units report the task they are held up on.
func waitingRig(t *testing.T, units ...string) (*rig, map[string]string) {
	r := newRig(t, units...)
	waiting := map[string]string{}
	r.s.cfg.Units = func(ctx context.Context) ([]ledger.UnitStatus, error) {
		st, err := r.units(ctx)
		for i := range st {
			if id, ok := waiting[st[i].ID]; ok {
				st[i].Task = &telemetry.TaskSummary{ID: id, State: work.Running, Waiting: "needs a tool"}
			}
		}
		return st, err
	}
	return r, waiting
}

// ack has a unit act on the cancel it was sent, if any.
func (r *rig) ack(unit string) bool {
	r.t.Helper()
	cmd, ok, _, err := r.work.Next(ctx, unit, work.KindCommand, r.clock.Now())
	if err != nil {
		r.t.Fatal(err)
	}
	if ok {
		if _, err := r.work.Apply(ctx, unit, cmd.ID, work.Done, 100, ""); err != nil {
			r.t.Fatal(err)
		}
	}
	return ok
}

// hold has the unit take the step's work and report it cannot go on.
func (r *rig) hold(waiting map[string]string, it work.Item) {
	r.t.Helper()
	r.run(it, work.Running, "needs a tool")
	waiting[it.Unit] = it.ID.String()
}

func TestStepLeavesAUnitWaitingForATool(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	r.hold(waiting, first)
	r.tick()

	// Not handed on while the first unit still holds it.
	r.tick()
	if got := r.get(j.ID); byKey(got, "a").State != StepWaiting || r.item(got, "a").ID != first.ID {
		t.Fatalf("before the cancel landed: %s", r.states(got))
	}
	if !r.ack(first.Unit) {
		t.Fatal("the unit was not told to stop")
	}
	r.tick()
	got := r.get(j.ID)
	if unit := r.item(got, "a").Unit; unit == first.Unit || byKey(got, "a").State != StepQueued {
		t.Fatalf("step = %s on %s", byKey(got, "a").State, unit)
	}
	// It had started, so the try is spent.
	if n := byKey(got, "a").Attempts; n != 2 {
		t.Errorf("attempts = %d", n)
	}
}

func TestAStepFinishedBeforeTheCancelLandsIsNotDoneAgain(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	r.hold(waiting, first)
	r.tick()
	if _, err := r.work.Apply(ctx, first.Unit, first.ID, work.Done, 100, ""); err != nil {
		t.Fatal(err)
	}
	r.tick()
	if got := r.get(j.ID); got.State != JobDone || r.item(got, "a").ID != first.ID {
		t.Fatalf("job %s: %s", got.State, r.states(got))
	}
}

func TestStepStaysOnAWaitingUnitWithNobodyToTakeIt(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	r.offline["crew-02"] = true
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	r.hold(waiting, first)
	r.tick()

	got := r.get(j.ID)
	if r.item(got, "a").ID != first.ID || byKey(got, "a").State != StepRunning {
		t.Fatalf("step = %s", r.states(got))
	}
}

func TestStepQueuedBehindAWaitingTaskMoves(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		r, waiting := waitingRig(t, "crew-01", "crew-02")
		r.offline["crew-02"] = true
		j := r.job(step("a"))
		r.tick()
		first := r.item(r.get(j.ID), "a")
		if delivered {
			if _, ok, _, _ := r.work.Next(ctx, first.Unit, "", r.clock.Now()); !ok {
				t.Fatal("not delivered")
			}
		}
		// The unit is held up on a task of an operator's, ahead of the step.
		waiting[first.Unit] = "0000000000000000"
		r.offline["crew-02"] = false
		r.tick()
		if r.ack(first.Unit) != delivered {
			t.Errorf("delivered %v: only a unit that has the step needs telling", delivered)
		}
		r.tick()

		got := r.get(j.ID)
		if unit := r.item(got, "a").Unit; unit != "crew-02" {
			t.Errorf("delivered %v: still on %s", delivered, unit)
		}
		// Nothing was tried, so nothing is spent.
		if n := byKey(got, "a").Attempts; n != 1 {
			t.Errorf("delivered %v: attempts = %d", delivered, n)
		}
	}
}

func TestAStepIsNotBouncedBetweenWaitingUnitsForEver(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	j := r.job(step("a"))
	r.tick()
	var last work.Item
	for range MaxAttempts {
		last = r.item(r.get(j.ID), "a")
		r.hold(waiting, last)
		r.tick()
		r.ack(last.Unit)
		delete(waiting, last.Unit)
		r.tick()
	}
	got := r.get(j.ID)
	if got.State != JobRunning || byKey(got, "a").Attempts != MaxAttempts || r.item(got, "a").ID != last.ID {
		t.Fatalf("job %s: %s attempts %d", got.State, r.states(got), byKey(got, "a").Attempts)
	}
}

// A removed unit never confirms the cancel, so nothing else would free the step.
func TestAStepMovingOffARemovedUnitIsStillHandedOn(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	removed := ""
	r.s.cfg.Declared = func(unit string) bool { return unit != removed }
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	r.hold(waiting, first)
	r.tick()
	removed = first.Unit
	r.tick()
	r.tick()
	if got := r.get(j.ID); r.item(got, "a").Unit == first.Unit {
		t.Fatalf("still on %s: %s", first.Unit, r.states(got))
	}
}

// A task queued on the unit by hand is not in the job's queue, so the unit
// looks free although it cannot start anything.
func TestAStepIsNeverMovedToAnotherWaitingUnit(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	waiting["crew-01"], waiting["crew-02"] = "0000000000000001", "0000000000000002"
	for range 4 {
		r.tick()
		if got := r.item(r.get(j.ID), "a"); got.ID != first.ID {
			t.Fatalf("moved from %s to %s", first.Unit, got.Unit)
		}
	}
}

func TestAWaitingUnitIsGivenNoNewStep(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	waiting["crew-01"] = "0000000000000001"
	j := r.job(step("a"), step("b"))
	r.tick()
	got := r.get(j.ID)
	for _, key := range []string{"a", "b"} {
		if unit := r.item(got, key).Unit; unit != "crew-02" {
			t.Errorf("step %s went to %s", key, unit)
		}
	}
}

// The unit's report that it took the step can trail its report that it waits.
func TestAStepAlreadyHeldUpSpendsTheTry(t *testing.T) {
	r, waiting := waitingRig(t, "crew-01", "crew-02")
	j := r.job(step("a"))
	r.tick()
	first := r.item(r.get(j.ID), "a")
	if _, ok, _, _ := r.work.Next(ctx, first.Unit, "", r.clock.Now()); !ok {
		t.Fatal("not delivered")
	}
	waiting[first.Unit] = first.ID.String()
	r.tick()
	r.ack(first.Unit)
	r.tick()
	if got := r.get(j.ID); byKey(got, "a").Attempts != 2 || r.item(got, "a").Unit == first.Unit {
		t.Fatalf("%s attempts %d", r.states(got), byKey(got, "a").Attempts)
	}
}

// The work can be finished by the time the store hands it back, when the pass
// that queued it was never saved.
func TestAStepWhoseWorkIsAlreadyDoneIsNotQueued(t *testing.T) {
	r := newRig(t, "crew-01")
	j := r.job(step("a"))
	it, err := r.work.EnqueueStep(ctx, "crew-01", j.Steps[0].Template, j.Operator, j.ID, j.Steps[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	r.run(it, work.Done, "")
	var woken []string
	r.s.cfg.NotifyWork = func(unit string) { woken = append(woken, unit) }
	r.tick()

	got := r.get(j.ID)
	if s := byKey(got, "a"); s.State != StepDone || s.Attempts != 0 || r.item(got, "a").ID != it.ID {
		t.Fatalf("step = %+v", s)
	}
	if len(r.notes) == 0 || len(woken) != 0 {
		t.Errorf("job notes %d, unit woken %v", len(r.notes), woken)
	}
	r.tick()
	if got := r.get(j.ID); got.State != JobDone {
		t.Errorf("job %s: %s", got.State, r.states(got))
	}
}
