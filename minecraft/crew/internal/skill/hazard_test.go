package skill

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

func TestNavigateGetsOutOfAWideHazard(t *testing.T) {
	t.Parallel()
	// Lava and magma make the floor; the rest stand on it.
	for name, y := range map[string]int32{"lava": 0, "magma": 0, "fire": 1, "soul_fire": 1, "sweet_berry_bush": 1, "powder_snow": 1, "wither_rose": 1} {
		for _, r := range []int32{1, 3, 5, 7} {
			w := flatWorld(24)
			w.fill(name, 10-r, y, 10-r, 10+r, y, 10+r)
			rg := newRig(t, w, feetAt(10, 1, 10))
			goal := protocol.BlockPos{20, 1, 10}
			if st, err := rg.run(NewNavigate(w, rg.self, goal, 0.8), 1500); st != Done || err != nil {
				t.Errorf("%s %d each way: status %v, err %v, at %v", name, r, st, err, rg.Pose().Feet)
			}
		}
	}
}

func TestNavigateStaysOutOfAHazardItStartsBeside(t *testing.T) {
	for _, name := range []string{"lava", "magma", "fire", "cactus", "sweet_berry_bush"} {
		y := int32(1)
		if name == "lava" || name == "magma" {
			y = 0
		}
		w := flatWorld(24)
		w.fill(name, 7, y, 3, 10, y, 17)
		start := feetAt(6, 1, 10)
		start[0] += 0.25
		r := newRig(t, w, start)
		goal := protocol.BlockPos{14, 1, 10}
		entered := false
		r.onTick = func() {
			f := r.Pose().Feet
			entered = entered || (f.X() > 7.3 && f.X() < 10.7 && f.Z() > 3.3 && f.Z() < 17.7)
		}
		if st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 1500); st != Done || err != nil || entered {
			t.Errorf("%s: status %v, err %v, went in %t, at %v", name, st, err, entered, r.Pose().Feet)
		}
		if _, err := path.FindFromPos(w, start[0], start[1], start[2], goal, 0); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNavigateGetsOutOfAHazardWithNoWayOn(t *testing.T) {
	t.Parallel()
	for name, y := range map[string]int32{"lava": 0, "fire": 1, "web": 1} {
		w := flatWorld(24)
		w.fill(name, 9, y, 9, 11, y, 11)
		w.fill("stone", 0, 1, 15, 23, 3, 15)
		rg := newRig(t, w, feetAt(10, 1, 10))
		st, err := rg.run(NewNavigate(w, rg.self, protocol.BlockPos{10, 1, 20}, 0.8), 1500)
		f := rg.Pose().Feet
		if st != Failed || !errors.Is(err, path.ErrNoPath) {
			t.Errorf("%s: status %v, err %v, at %v", name, st, err, f)
		}
		if f.X() > 9 && f.X() < 12 && f.Z() > 9 && f.Z() < 12 {
			t.Errorf("%s: still in it at %v", name, f)
		}
	}
}

// Nothing beside a walled-off block can be walked to, but from in a hazard the
// choice of where to stand still has to be what gets the unit out.
func TestAStandCellIsStillChosenToGetOutOfAHazard(t *testing.T) {
	t.Parallel()
	w := flatWorld(24)
	w.fill("lava", 9, 0, 9, 11, 0, 11)
	w.fill("stone", 0, 1, 15, 23, 3, 15)
	pose := act.Pose{Feet: feetAt(10, 1, 10), OnGround: true}
	block := protocol.BlockPos{10, 1, 20}
	for name, choose := range map[string]func(path.Blocks, protocol.BlockPos, act.Pose) (protocol.BlockPos, bool){
		"under": func(w path.Blocks, b protocol.BlockPos, p act.Pose) (protocol.BlockPos, bool) {
			return standUnder(w, b, p, func(protocol.BlockPos) bool { return true })
		},
		"level": standLevel,
	} {
		if c, ok := choose(w, block, pose); !ok {
			t.Errorf("%s: no choice, so the unit stays in the lava", name)
		} else if _, err := path.FindFromPos(w, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c, 0); !errors.Is(err, path.ErrOnlyOut) {
			t.Errorf("%s: %v: %v", name, c, err)
		}
	}
}

func TestAChestVisitAndAClimbStillWalkOutOfAHazard(t *testing.T) {
	t.Parallel()
	w := flatWorld(24)
	w.fill("lava", 9, 0, 9, 11, 0, 11)
	w.fill("stone", 0, 1, 15, 23, 3, 15)
	rg := newRig(t, w, feetAt(10, 1, 10))
	chest := protocol.BlockPos{10, 1, 20}
	w.fill("chest", 10, 1, 20, 10, 1, 20)
	var approach chestApproach
	if nav, res := approach.pick(w, chest, rg.Pose()); nav == nil {
		t.Errorf("chest: no walk, result %v", res)
	}
	c := &climber{world: w, self: rg.self, goal: protocol.BlockPos{10, 1, 20}}
	if done, err := c.step(rg); !done || err != nil {
		t.Errorf("climb: done %t, err %v; want the walk out to come first", done, err)
	}
}
