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
