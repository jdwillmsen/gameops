package skill

import (
	"context"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// yard is a flat field with a quarry near one end, the other end further from
// it than a Mine looks.
func yard() (simWorld, Area) {
	w := flatWorld(64)
	w.fill("stone", 9, 1, 9, 11, 2, 11)
	return w, Area{Min: protocol.BlockPos{8, 1, 8}, Max: protocol.BlockPos{12, 3, 12}}
}

// carry moves the unit as a fight and a retreat do, with the skill stopped.
func carry(r *rig, s Skill, to mgl32.Vec3) {
	if st, ok := s.(Stopper); ok {
		st.Stop(r)
	}
	r.send(&packet.CorrectPlayerMovePrediction{Position: to.Add(mgl32.Vec3{0, 1.62, 0}), OnGround: true})
	if err := r.Tick(actIdle(r)); err != nil {
		r.t.Fatal(err)
	}
	if rs, ok := s.(Resumer); ok {
		rs.Resume()
	}
}

func stepN(t *testing.T, r *rig, s Skill, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("step %d: status %v, err %v", i, st, err)
		}
	}
}

func TestMineWalksBackToItsAreaAfterBeingCarriedOff(t *testing.T) {
	t.Parallel()
	w, area := yard()
	r := withPickaxe(newRig(t, w, feetAt(5, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area))
	stepN(t, r, m, 40)
	carry(r, m, feetAt(50, 1, 10))
	st, err := r.run(m, 3000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// A second fight during the walk back must not use up the one walk.
func TestMineKeepsWalkingBackAfterAnotherFight(t *testing.T) {
	t.Parallel()
	w, area := yard()
	r := withPickaxe(newRig(t, w, feetAt(5, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area))
	stepN(t, r, m, 40)
	carry(r, m, feetAt(50, 1, 10))
	stepN(t, r, m, 20)
	carry(r, m, feetAt(55, 1, 40))
	st, err := r.run(m, 3000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// Without an area the unit goes back to where it was breaking blocks.
func TestMineWalksBackToWhereItWasWorking(t *testing.T) {
	t.Parallel()
	w, _ := yard()
	r := withPickaxe(newRig(t, w, feetAt(5, 1, 10)))
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0)
	stepN(t, r, m, 80)
	carry(r, m, feetAt(50, 1, 10))
	st, err := r.run(m, 3000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// A task started where a fight left the unit has broken nothing yet.
func TestMineStartedFarFromItsAreaWalksThere(t *testing.T) {
	t.Parallel()
	w, area := yard()
	r := withPickaxe(newRig(t, w, feetAt(50, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area))
	st, err := r.run(m, 3000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestMineWithAnEmptiedAreaStillFailsFromAfar(t *testing.T) {
	t.Parallel()
	w, area := yard()
	r := withPickaxe(newRig(t, w, feetAt(5, 1, 10)))
	log := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area), Reporting(WithLogger(log)))
	stepN(t, r, m, 40)
	w.fill("air", 9, 1, 9, 11, 2, 11)
	carry(r, m, feetAt(50, 1, 10))
	st, err := r.run(m, 60)
	if st != Failed || err == nil || err.Error() != "no reachable stone in the area" {
		t.Fatalf("status %v, err %v", st, err)
	}
	wantSourceLog(t, log, whyNoneLeft, "mine_no_source")
}

func TestMineGivesUpWhenTheWayBackIsBlocked(t *testing.T) {
	t.Parallel()
	w, area := yard()
	r := withPickaxe(newRig(t, w, feetAt(5, 1, 10)))
	log := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area), Reporting(WithLogger(log)))
	stepN(t, r, m, 40)
	w.fill("bedrock", 30, 1, 0, 30, 6, 63)
	carry(r, m, feetAt(50, 1, 10))
	st, err := r.run(m, 3000)
	if st != Failed || err == nil || err.Error() != "no reachable stone in the area" {
		t.Fatalf("status %v, err %v", st, err)
	}
	wantSourceLog(t, log, whyTooFar, "mine_walk_back", "mine_no_source")
}

// wantSourceLog checks the events about finding work, and the reason the last
// one gave.
func wantSourceLog(t *testing.T, log *capture, why string, events ...string) {
	t.Helper()
	var got []logLine
	for _, l := range log.lines {
		if l.event == "mine_walk_back" || l.event == "mine_no_source" {
			got = append(got, l)
		}
	}
	if len(got) != len(events) {
		t.Fatalf("logged %v, want %v", got, events)
	}
	for i, l := range got {
		if l.event != events[i] {
			t.Errorf("event %d = %s, want %s", i, l.event, events[i])
		}
	}
	if got[len(got)-1].fields["why"] != why {
		t.Errorf("why = %v, want %s", got[len(got)-1].fields["why"], why)
	}
}

func TestFellWalksBackToItsGroveAfterBeingCarriedOff(t *testing.T) {
	t.Parallel()
	w := flatWorld(64)
	for _, x := range []int32{9, 12} {
		w.fill("oak_log", x, 1, 10, x, 2, 10)
	}
	area := Area{Min: protocol.BlockPos{8, 1, 8}, Max: protocol.BlockPos{14, 4, 12}}
	r := newRig(t, w, feetAt(5, 1, 10))
	r.give(0, idAxe, 1)
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 4, 0, []MineOption{InArea(area)})
	stepN(t, r, f, 30)
	carry(r, f, feetAt(50, 1, 10))
	st, err := r.run(f, 3000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}
