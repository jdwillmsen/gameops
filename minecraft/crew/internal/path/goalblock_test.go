package path

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestAGoalHoldingAFloatingBlockIsNotMovedToTheFloorUnderIt(t *testing.T) {
	stair := map[string]any{"weirdo_direction": int32(0), "minecraft:corner": "none"}
	w := statedFlat()
	w.set(2, 4, 0, "oak_stairs", stair)
	if c, _ := Landing(w, protocol.BlockPos{2, 4, 0}); c != (protocol.BlockPos{2, 5, 0}) {
		t.Errorf("a goal in a stair's cell lands in %v, want on top of the stair", c)
	}

	w = statedFlat()
	w.set(2, 4, 0, "stone", nil)
	if c, _ := Landing(w, protocol.BlockPos{2, 5, 0}); c != (protocol.BlockPos{2, 5, 0}) {
		t.Errorf("a goal on a floating block moved to %v", c)
	}
	if c, _ := Landing(w, protocol.BlockPos{2, 4, 0}); c != (protocol.BlockPos{2, 5, 0}) {
		t.Errorf("a goal inside a floating block lands in %v, want on top", c)
	}
	if c, _ := Landing(w, protocol.BlockPos{2, 3, 0}); c != (protocol.BlockPos{2, 1, 0}) {
		t.Errorf("a goal in mid-air under it lands in %v, want the floor", c)
	}
	// A thick block has no standing spot on top either: never the floor below.
	w.set(2, 5, 0, "stone", nil)
	if c, _ := Landing(w, protocol.BlockPos{2, 4, 0}); c != (protocol.BlockPos{2, 4, 0}) {
		t.Errorf("a goal inside a wall moved to %v", c)
	}
}

// The lab's stair lane: single floating stairs, each a block higher and a
// cell further along than the last.
func TestTheTopOfAFloatingStairRunIsReachedByClimbingIt(t *testing.T) {
	w := statedFlat()
	for s := int32(0); s < 4; s++ {
		w.set(3, 1+s, 2+s, "oak_stairs", map[string]any{"weirdo_direction": int32(0), "minecraft:corner": "none"})
	}
	goal, _ := Landing(w, protocol.BlockPos{3, 4, 5})
	plan, err := Find(w, protocol.BlockPos{3, 1, 0}, goal, 0)
	if err != nil {
		t.Fatal(err)
	}
	if end := plan[len(plan)-1]; end != (protocol.BlockPos{3, 5, 5}) {
		t.Fatalf("plan %v ends at %v, want on top of the last stair", plan, end)
	}
}
