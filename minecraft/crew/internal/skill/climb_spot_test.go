package skill

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// roofed is a hollow under a stone roof with its top at y 6, open to the sky
// only from x 10 to 12.
func roofed(open bool) simWorld {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 12, 23)
	w.fill("stone", 0, 5, 0, 23, 5, 23)
	if open {
		w.fill("air", 10, 5, 0, 12, 5, 23)
	}
	return w
}

func TestClimbUnderARoofWalksToWhereAPillarGetsOut(t *testing.T) {
	t.Parallel()
	w := roofed(true)
	r := newRig(t, w, feetAt(5, 1, 5))
	r.give(1, idCobblestone, 16)
	c := &climber{world: w, self: r.self, goal: protocol.BlockPos{5, 6, 5}}
	for i := 0; i < 1000; i++ {
		done, err := c.step(r)
		if err != nil {
			t.Fatalf("tick %d at %v: %v", i, r.Pose().Feet, err)
		}
		if done {
			if y := r.Pose().Feet.Y(); y < 4.9 {
				t.Fatalf("done at height %v", y)
			}
			return
		}
	}
	t.Fatalf("never got out, at %v", r.Pose().Feet)
}

func TestClimbUnderARoofWithNoOpeningStillGivesUp(t *testing.T) {
	t.Parallel()
	w := roofed(false)
	r := newRig(t, w, feetAt(5, 1, 5))
	r.give(1, idCobblestone, 16)
	c := &climber{world: w, self: r.self, goal: protocol.BlockPos{5, 6, 5}}
	for i := 0; i < 1000; i++ {
		if _, err := c.step(r); err != nil {
			if !errors.Is(err, errClimbNoHelp) || r.jumps != 0 || r.placed != 0 {
				t.Fatalf("err %v after %d jumps", err, r.jumps)
			}
			return
		}
	}
	t.Fatal("never gave up")
}

// run climbs until done, failing the test on an error.
func climbOut(t *testing.T, w simWorld, goal protocol.BlockPos) {
	t.Helper()
	r := newRig(t, w, feetAt(5, 1, 5))
	r.give(1, idCobblestone, 16)
	c := &climber{world: w, self: r.self, goal: goal}
	for i := 0; i < 3000; i++ {
		done, err := c.step(r)
		if err != nil {
			t.Fatalf("tick %d at %v: %v", i, r.Pose().Feet, err)
		}
		if done {
			return
		}
	}
	t.Fatalf("never got out, at %v", r.Pose().Feet)
}

// Open columns behind a wall are no use, and must not use up the tries.
func TestClimbDoesNotSpendItsTriesOnColumnsItCannotReach(t *testing.T) {
	t.Parallel()
	w := roofed(false)
	w.fill("air", 12, 5, 0, 13, 5, 23)
	w.fill("stone", 4, 1, 0, 4, 4, 23)
	w.fill("air", 0, 5, 0, 3, 5, 23)
	climbOut(t, w, protocol.BlockPos{5, 6, 5})
}

// A pillar cannot start in a cell that already holds a block.
func TestClimbPicksNoColumnWithABlockInItsFirstCell(t *testing.T) {
	t.Parallel()
	w := roofed(true)
	w.fill("stone_slab", 10, 1, 4, 10, 1, 6)
	climbOut(t, w, protocol.BlockPos{5, 6, 5})
}

// A trapped unit's goal can be a ledge out in the middle of a walled room,
// where the columns along the walls outnumber the ones it may try.
func TestTrappedClimbFindsALedgeOutInTheOpenOfAWalledRoom(t *testing.T) {
	t.Parallel()
	w := flatWorld(20)
	w.fill("air", 0, 1, 0, 19, 14, 19)
	w.fill("stone", 0, 1, 0, 15, 12, 0)
	w.fill("stone", 0, 1, 15, 15, 12, 15)
	w.fill("stone", 0, 1, 0, 0, 12, 15)
	w.fill("stone", 15, 1, 0, 15, 12, 15)
	w.fill("stone", 7, 3, 7, 8, 3, 8)
	goal := protocol.BlockPos{7, 4, 7}
	r := newRig(t, w, feetAt(11, 1, 7))
	r.give(1, idCobblestone, 16)
	c := &climber{world: w, self: r.self, goal: goal}
	for i := 0; i < 3000; i++ {
		done, err := c.step(r)
		if err != nil {
			t.Fatalf("tick %d at %v: %v", i, r.Pose().Feet, err)
		}
		if done {
			return
		}
	}
	t.Fatalf("never got out, at %v", r.Pose().Feet)
}

func TestOnlyASolidSafeBlockPutsAColumnBesideASide(t *testing.T) {
	for _, hazard := range []string{"lava", "water", "cactus", "magma", "fire", "web"} {
		w := flatWorld(24)
		w.fill("air", 0, 1, 0, 23, 12, 23)
		w[protocol.BlockPos{11, 1, 8}] = hazard
		w[protocol.BlockPos{4, 1, 8}] = "stone"
		c := &climber{world: w, besideFirst: true}

		first := c.spotsNear(protocol.BlockPos{9, 1, 8})[0]

		if dx, dz := first.X()-4, first.Z()-8; dx*dx+dz*dz != 1 {
			t.Errorf("%s: first spot %v, want one beside the stone", hazard, first)
		}
	}
}
