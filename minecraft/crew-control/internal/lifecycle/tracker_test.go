package lifecycle

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// Every pair of states, so a move added or lost has to be written here too.
func TestTransitionTable(t *testing.T) {
	want := map[[2]State]bool{}
	for _, p := range [][2]State{
		{none, Requested},
		{Requested, Provisioning}, {Requested, Failed}, {Requested, Retired},
		{Provisioning, Joining}, {Provisioning, Ready}, {Provisioning, Failed},
		{Joining, Kitting}, {Joining, Ready}, {Joining, Failed},
		{Kitting, Ready}, {Kitting, Joining}, {Kitting, Failed},
		{Ready, Working}, {Ready, Joining}, {Ready, Draining}, {Ready, Failed},
		{Working, Ready}, {Working, Joining}, {Working, Draining}, {Working, Failed},
		{Draining, Ready}, {Draining, Offboarding}, {Draining, Failed},
		{Offboarding, Retired}, {Offboarding, Failed},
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
}

func newSim(t *testing.T) *sim {
	s := &sim{t: t, now: time.Unix(1_000_000, 0), units: []Unit{{ID: "crew-01", Name: "Agate", World: "crew-lab"}}}
	s.tr = New(func(c Change) { s.log = append(s.log, c) })
	s.tr.Restore(nil, s.now)
	return s
}

// run ticks once a second for d with the same reading.
func (s *sim) run(d time.Duration, r Reading) {
	for range int(d / time.Second) {
		s.now = s.now.Add(time.Second)
		s.tr.Tick(s.now, s.units, true, map[string]Reading{"crew-01": r})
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

func TestWorkIsNotRecorded(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	s.log = nil
	busy := inWorld
	busy.Working = true
	s.run(2*time.Second, busy)
	if s.state() != Working {
		t.Fatalf("state = %s", s.state())
	}
	s.run(2*time.Second, inWorld)
	if s.state() != Ready || len(s.log) != 0 {
		t.Fatalf("state = %s, changes = %+v", s.state(), s.log)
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
	s.run(2*time.Hour, Reading{Reached: true})
	r, _ := s.tr.Get("crew-01")
	if !r.Exhausted() || r.Reason != ReasonJoinFailed {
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
	s.run(time.Minute, inWorld)
	if s.state() != Ready {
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

func TestAServingUnitRemovedIsNotRetired(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, inWorld)
	s.tr.Tick(s.now, nil, true, nil)
	if s.state() != Ready || len(s.tr.List(true)) != 0 {
		t.Fatalf("state = %s, listed %d", s.state(), len(s.tr.List(true)))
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
