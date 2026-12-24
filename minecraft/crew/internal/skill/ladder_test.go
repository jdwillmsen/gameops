package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A ladder with no states stands against the block on its +z side.
func TestNavigateClimbsALadderOntoALedge(t *testing.T) {
	for h := int32(2); h <= 4; h++ {
		w := flatWorld(12)
		w.fill("dirt", 0, 1, 6, 11, h, 11)
		w.fill("ladder", 3, 1, 5, 3, h, 5)
		r := newRig(t, w, feetAt(3, 1, 1))
		goal := protocol.BlockPos{5, h + 1, 8}
		st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 400)
		if st != Done || err != nil {
			t.Errorf("ledge %d: status %v, err %v, at %v", h, st, err, r.Pose().Feet)
			continue
		}
		near(t, r, goal, 0.8)
	}
}

func TestNavigateComesBackDownALadder(t *testing.T) {
	for _, h := range []int32{2, 4, 8, 31} {
		w := flatWorld(12)
		w.fill("air", 0, 1, 0, 11, h+4, 11)
		w.fill("dirt", 0, 1, 6, 11, h, 11)
		w.fill("ladder", 3, 1, 5, 3, h, 5)
		r := newRig(t, w, feetAt(3, 1, 1))
		for _, goal := range []protocol.BlockPos{{5, h + 1, 8}, {3, 1, 1}} {
			st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 1500)
			if st != Done || err != nil {
				t.Errorf("ledge %d to %v: status %v, err %v, at %v", h, goal, st, err, r.Pose().Feet)
				break
			}
			near(t, r, goal, 0.8)
		}
		if len(r.falls) > 0 {
			t.Logf("falls: %v", r.falls)
		}
	}
}

// A fight or a correction drops the plan; part way up, the unit slides back to
// the foot of the ladder before planning again rather than stepping off it.
func TestANavigatorInterruptedPartWayUpALadderDoesNotStepOff(t *testing.T) {
	w := flatWorld(12)
	w.fill("air", 0, 1, 0, 11, 12, 11)
	w.fill("dirt", 0, 1, 6, 11, 8, 11)
	w.fill("ladder", 3, 1, 5, 3, 8, 5)
	r := newRig(t, w, feetAt(3, 1, 1))
	goal := protocol.BlockPos{5, 9, 8}
	nav := NewNavigate(w, r.self, goal, 0.8).(*Navigate)
	interrupted := false
	highest := float32(0)
	r.onTick = func() {
		f := r.Pose().Feet
		if !interrupted && f.Y() > 5 {
			interrupted, highest = true, f.Y()
			nav.Resume()
		} else if interrupted && f.Y() < highest-1 && f.Z() < 5 {
			t.Fatalf("left the ladder in mid-air at %v", f)
		}
	}
	if st, err := r.run(nav, 1500); st != Done || err != nil || !interrupted {
		t.Fatalf("status %v, err %v, interrupted %t, at %v", st, err, interrupted, r.Pose().Feet)
	}
}
