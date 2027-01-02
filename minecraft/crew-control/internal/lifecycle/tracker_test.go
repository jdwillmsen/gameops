package lifecycle

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// Every pair of states, so a move added or lost has to be written here too.
func TestTransitionTable(t *testing.T) {
	want := map[[2]State]bool{}
	for _, p := range [][2]State{
		{none, Requested}, {none, Ready},
		{Requested, Provisioning}, {Requested, Failed}, {Requested, Retired},
		{Provisioning, Joining}, {Provisioning, Ready}, {Provisioning, Failed},
		{Joining, Kitting}, {Joining, Ready}, {Joining, Failed},
		{Kitting, Ready}, {Kitting, Joining}, {Kitting, Failed},
		{Ready, Working}, {Ready, Joining}, {Ready, Draining}, {Ready, Failed},
		{Working, Ready}, {Working, Joining}, {Working, Draining}, {Working, Failed},
		{Draining, Ready}, {Draining, Offboarding}, {Draining, Failed}, {Draining, Provisioning},
		// A drain can be asked for however far a unit has got, and a lost one
		// comes back to it.
		{Requested, Draining}, {Provisioning, Draining}, {Joining, Draining}, {Kitting, Draining}, {Failed, Draining},
		{Offboarding, Provisioning}, {Offboarding, Retired}, {Offboarding, Failed},
		{Failed, Provisioning}, {Failed, Joining}, {Failed, Kitting}, {Failed, Offboarding}, {Failed, Retired},
	} {
		want[p] = true
	}
	all := append([]State{none}, States...)
	for _, from := range all {
		for _, to := range all {
			if got := Allowed(from, to); got != want[[2]State{from, to}] {
				t.Errorf("%q to %q allowed = %v", from, to, got)
			}
		}
	}
}

type sim struct {
	t     *testing.T
	tr    *Tracker
	now   time.Time
	units []Unit
	log   []Change
	// degraded is the kit failure the unit reports.
	degraded string
	// others is what the other units' polls say.
	others map[string]Reading
}

func newSim(t *testing.T) *sim {
	s := &sim{t: t, now: time.Unix(1_000_000, 0), units: []Unit{{ID: "crew-01", Name: "Agate", World: "crew-lab"}}}
	s.tr = New(func(c Change) { s.log = append(s.log, c) })
	// Restored long ago, so that the wait to adopt a running unit is over.
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	return s
}

// run ticks once a second for d with the same reading.
func (s *sim) run(d time.Duration, r Reading) {
	for range int(d / time.Second) {
		s.now = s.now.Add(time.Second)
		readings := map[string]Reading{"crew-01": r}
		maps.Copy(readings, s.others)
		s.tr.Tick(s.now, s.units, true, readings)
	}
}

func (s *sim) state() State {
	r, _ := s.tr.Get("crew-01")
	return r.State
}

func (s *sim) path() []State {
	var out []State
	for _, c := range s.log {
		out = append(out, c.To)
	}
	return out
}

var inWorld = Reading{Reached: true, InWorld: true, SessionID: "aaaaaaaaaaaa"}

func TestLegacyUnitBecomesReady(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Second, Reading{Reached: true})
	if s.state() != Provisioning {
		t.Fatalf("state = %s", s.state())
	}
	s.run(30*time.Second, inWorld)
	if want := []State{Requested, Provisioning, Ready}; !slices.Equal(s.path(), want) {
		t.Fatalf("path = %v", s.path())
	}
}

func TestRestartShowsJoiningThenReady(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	s.log = nil
	again := inWorld
	again.SessionID = "bbbbbbbbbbbb"
	s.run(time.Minute, again)
	if want := []State{Joining, Ready}; !slices.Equal(s.path(), want) || s.log[0].Reason != ReasonSessionLost {
		t.Fatalf("changes = %+v", s.log)
	}
}

func TestShortTasksWriteNothing(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	s.log = nil
	busy := inWorld
	busy.Working = true
	for range 1000 {
		s.run(time.Second, busy)
		if s.state() != Working {
			t.Fatalf("state = %s", s.state())
		}
		s.run(time.Second, inWorld)
	}
	if s.state() != Ready || len(s.log) != 0 {
		t.Fatalf("state = %s, %d rows", s.state(), len(s.log))
	}
}

func TestFirstRunAdoptsARunningFleet(t *testing.T) {
	s := newSim(t)
	s.tr = New(func(c Change) { s.log = append(s.log, c) })
	s.tr.Restore(nil, s.now)
	var units []Unit
	readings := map[string]Reading{}
	for i := range 26 {
		id := fmt.Sprintf("crew-%02d", i+1)
		units = append(units, Unit{ID: id, World: "crew-lab"})
		readings[id] = inWorld
	}
	// The poller has nothing to say on its first ticks.
	s.tr.Tick(s.now, units, false, nil)
	for range 60 {
		s.now = s.now.Add(time.Second)
		s.tr.Tick(s.now, units, false, readings)
	}
	if len(s.log) != 26 {
		t.Fatalf("%d rows", len(s.log))
	}
	for _, c := range s.log {
		if c.From != none || c.To != Ready || c.Reason != "" {
			t.Fatalf("change = %+v", c)
		}
	}
}

func TestAUnitNotInTheWorldIsAskedForAfterTheWait(t *testing.T) {
	s := newSim(t)
	s.tr = New(func(c Change) { s.log = append(s.log, c) })
	s.tr.Restore(nil, s.now)
	s.run(provisionBudget-time.Second, Reading{Reached: true})
	if len(s.log) != 0 {
		t.Fatalf("changes = %+v", s.log)
	}
	s.run(3*time.Second, Reading{Reached: true})
	if want := []State{Requested, Provisioning}; !slices.Equal(s.path(), want) {
		t.Fatalf("path = %v", s.path())
	}
}

func TestLostContactFailsAndRecovers(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	s.run(LostAfter+2*time.Second, Reading{})
	if r, _ := s.tr.Get("crew-01"); r.State != Failed || r.Reason != ReasonHeartbeatLost || r.Exhausted() {
		t.Fatalf("record = %+v", r)
	}
	s.run(time.Hour, Reading{})
	s.run(time.Minute, inWorld)
	if s.state() != Ready {
		t.Fatalf("state = %s", s.state())
	}
}

func TestJoinFailureStopsAfterThreeAndStillRecovers(t *testing.T) {
	s := newSim(t)
	// A unit that reports itself, which is the only kind that can fail to join.
	s.tr.Restore([]Change{{Unit: "crew-01", World: "crew-lab", To: Provisioning, At: s.now, Hello: true}}, s.now)
	s.withNeighbour()
	s.beating(2*time.Hour, Reading{Reached: true}, sessionA, PhaseJoining)
	r, _ := s.tr.Get("crew-01")
	if !r.Exhausted() || r.Reason != ReasonSpawnTimeout {
		t.Fatalf("record = %+v", r)
	}
	failures := 0
	for _, c := range s.log {
		if c.To == Failed {
			failures++
		}
	}
	if failures != attemptsMax {
		t.Errorf("failed %d times", failures)
	}
	// It reports itself, so only its own word makes it ready again.
	s.beating(time.Minute, inWorld, sessionA, PhaseKitting)
	if s.state() != Failed {
		t.Fatalf("state = %s", s.state())
	}
	s.beating(time.Second, inWorld, sessionA, PhaseReady)
	if s.state() != Ready {
		t.Fatalf("state = %s", s.state())
	}
}

// A unit can be out of the world on purpose, or waiting for its server.
func TestALegacyUnitOutOfTheWorldNeverFails(t *testing.T) {
	parked := Reading{Reached: true}
	s := newSim(t)
	s.run(2*time.Hour, parked)
	if want := []State{Requested, Provisioning}; !slices.Equal(s.path(), want) {
		t.Fatalf("path = %v", s.path())
	}

	s = newSim(t)
	s.run(time.Minute, inWorld)
	s.log = nil
	s.run(2*time.Hour, Reading{Reached: true, SessionID: "bbbbbbbbbbbb"})
	if want := []State{Joining}; !slices.Equal(s.path(), want) {
		t.Fatalf("path = %v", s.path())
	}
}

func TestAnUnheardUnitThatAnswersIsNoLongerFailed(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Hour, Reading{})
	s.run(time.Minute, Reading{Reached: true})
	if s.state() != Provisioning {
		t.Fatalf("state = %s", s.state())
	}
}

func TestRestoreWritesNothingForAnUnchangedUnit(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	last := s.log[len(s.log)-1]

	fresh := newSim(t)
	fresh.tr = New(func(c Change) { fresh.log = append(fresh.log, c) })
	fresh.run(time.Minute, inWorld)
	if len(fresh.log) != 0 {
		t.Fatal("moved before its history was read")
	}
	fresh.tr.Restore([]Change{last}, fresh.now)
	fresh.run(time.Minute, inWorld)
	if len(fresh.log) != 0 || fresh.state() != Ready {
		t.Fatalf("state = %s, changes = %+v", fresh.state(), fresh.log)
	}
}

func TestRemovalRetiresOnlyFromACompleteList(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Second, Reading{})
	s.tr.Tick(s.now, nil, false, nil)
	if s.state() != Requested {
		t.Fatalf("an incomplete list retired: %s", s.state())
	}
	s.tr.Tick(s.now, nil, true, nil)
	if s.state() != Retired || len(s.tr.List(false)) != 0 || len(s.tr.List(true)) != 1 {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAServingUnitRemovedFailsThenRetires(t *testing.T) {
	for _, work := range []bool{false, true} {
		s := newSim(t)
		busy := inWorld
		busy.Working = work
		s.run(time.Minute, busy)
		s.log, s.units = nil, nil
		s.run(LostAfter/2, Reading{})
		if len(s.log) != 0 || len(s.tr.List(true)) != 0 {
			t.Fatalf("changes = %+v", s.log)
		}
		s.run(LostAfter, Reading{})
		if want := []State{Failed, Retired}; !slices.Equal(s.path(), want) {
			t.Fatalf("path = %v", s.path())
		}
	}
}

func TestARetiredUnitDeclaredAgainStartsOver(t *testing.T) {
	s := newSim(t)
	units := s.units
	s.run(2*time.Second, Reading{})
	s.tr.Tick(s.now, nil, true, nil)
	s.log, s.units = nil, units
	s.run(time.Minute, inWorld)
	if want := []State{Requested, Provisioning, Ready}; !slices.Equal(s.path(), want) || s.log[0].From != none {
		t.Fatalf("changes = %+v", s.log)
	}
}

// A stored state can be days old, and its age says nothing about how long this
// process has waited.
func TestRestoreRestartsTheBudgets(t *testing.T) {
	for _, state := range []State{Requested, Provisioning, Joining, Kitting} {
		s := newSim(t)
		s.tr.Restore([]Change{{Unit: "crew-01", World: "crew-lab", To: state, At: s.now.Add(-48 * time.Hour)}}, s.now)
		s.run(2*time.Second, Reading{})
		if s.state() != state {
			t.Errorf("%s restored moved to %s at once", state, s.state())
		}
	}
}

func TestAnUnheardRetryIsNotCalledAJoinFailure(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Hour, Reading{})
	if r, _ := s.tr.Get("crew-01"); !r.Exhausted() || r.Reason != ReasonPodUnreachable {
		t.Fatalf("record = %+v", r)
	}
}

func TestAReconnectWaitsBeforeReady(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	again := inWorld
	again.SessionID = "bbbbbbbbbbbb"
	s.run(legacyGrace/2, again)
	if s.state() != Joining {
		t.Fatalf("state = %s", s.state())
	}
}

func TestLatestReadsHistoryBack(t *testing.T) {
	store := events.NewMemory()
	s := newSim(t)
	s.run(time.Minute, inWorld)
	for _, c := range s.log {
		if err := store.Append(context.Background(), []events.Event{Event(c)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Latest(context.Background(), store.Query, []string{"crew-01", "crew-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].To != Ready || got[0].World != "crew-lab" || got[0].SessionID != inWorld.SessionID {
		t.Fatalf("latest = %+v", got)
	}
}

// A unit moved from a hidden world to an open one would otherwise show there
// what it said of itself in the hidden one.
func TestAUnitThatChangesWorldLeavesItsFactsBehind(t *testing.T) {
	moved := []Unit{{ID: "crew-01", Name: "Agate", World: "open"}}
	facts := &Facts{KitRev: "k7"}

	t.Run("while running", func(t *testing.T) {
		s := newSim(t)
		s.run(time.Minute, inWorld)
		if _, err := s.tr.Hello("crew-01", inWorld.SessionID, PhaseReady, "", *facts, s.now); err != nil {
			t.Fatal(err)
		}
		s.run(time.Second, inWorld)
		if r, _ := s.tr.Get("crew-01"); r.facts == nil {
			t.Fatal("the facts went without a move")
		}
		s.units = moved
		s.run(time.Second, inWorld)
		if r, _ := s.tr.Get("crew-01"); r.World != "open" || r.facts != nil {
			t.Errorf("in %q with %+v", r.World, r.facts)
		}
	})
	t.Run("across a restart", func(t *testing.T) {
		now := time.Unix(1_000_000, 0)
		stored := []Change{{Unit: "crew-01", Name: "Agate", World: "crew-lab", To: Ready, At: now, Facts: facts}}
		tr := New(func(Change) {})
		tr.Restore(stored, now)
		tr.Tick(now, moved, true, nil)
		if r, _ := tr.Get("crew-01"); r.World != "open" || r.facts != nil {
			t.Errorf("in %q with %+v", r.World, r.facts)
		}
		tr.Restore(stored, now)
		if r, _ := tr.Get("crew-01"); r.World != "open" || r.facts != nil {
			t.Errorf("read again: in %q with %+v", r.World, r.facts)
		}
	})
}
