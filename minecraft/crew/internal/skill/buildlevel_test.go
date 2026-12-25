package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var sidewaysPiston = map[string]any{"facing_direction": int32(2)}

// readBack makes the world report the wanted states for whatever is placed.
func readBack(r *rig, cw clickWorld, w simWorld, cells []BuildCell, placed func(BuildCell)) {
	r.onPlaced = func(_ *protocol.UseItemTransactionData, at protocol.BlockPos, _ float32) {
		for _, c := range cells {
			if c.Pos == at && w[at] == c.Block {
				cw.states[at] = c.States
				placed(c)
			}
		}
	}
}

// A sideways piston placed from well above turns upward, so the unit walks
// down to its level first.
func TestBuildStepsDownBeforePlacingAPiston(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	w[protocol.BlockPos{3, 1, 5}] = "stone"
	w[protocol.BlockPos{3, 2, 5}] = "stone"
	w[protocol.BlockPos{2, 1, 5}] = "stone"
	w[protocol.BlockPos{5, 1, 6}] = "stone"
	cells := []BuildCell{{Pos: protocol.BlockPos{5, 1, 5}, Block: "piston", States: sidewaysPiston}}
	r := creativeRig(t, w, 3, 3, 5)
	r.goCreative()
	cw := clickWorld{w, map[protocol.BlockPos]map[string]any{}}
	placed := 0
	readBack(r, cw, w, cells, func(c BuildCell) {
		placed++
		if y := r.Pose().Feet.Y(); y > float32(c.Pos.Y())+0.25 {
			t.Errorf("placed with the feet at height %.2f", y)
		}
	})
	b := NewBuild(cw, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 4000); st != Done || err != nil || placed != 1 {
		t.Fatalf("%v, %v, placed %d, %+v, feet %v", st, err, placed, b.Report(), r.Pose().Feet)
	}
}

// From a pillar there is no stepping down, so the piston is set aside for the
// ground.
func TestBuildHoldsAPistonWhileOnAPillar(t *testing.T) {
	w := flatWorld(14)
	for y := int32(1); y <= 2; y++ {
		w[protocol.BlockPos{3, y, 5}] = "stone"
	}
	w[protocol.BlockPos{5, 1, 6}] = "stone"
	cell := BuildCell{Pos: protocol.BlockPos{5, 1, 5}, Block: "piston", States: sidewaysPiston}
	r := creativeRig(t, w, 3, 3, 5)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{cell}})
	recipe, ok := tableRecipe(cell)
	if !ok {
		t.Fatal("no recipe for a sideways piston")
	}
	b.perch = &perch{base: protocol.BlockPos{3, 1, 5}, height: 2, up: true}
	before := r.Pose().Feet
	if o := b.clickCell(r, cell, recipe); o.st != Running {
		t.Fatalf("outcome %+v", o)
	}
	if w[cell.Pos] == cell.Block || r.Pose().Feet != before {
		t.Errorf("cell holds %q, feet %v to %v", w[cell.Pos], before, r.Pose().Feet)
	}
	if len(b.perch.held) != 1 || b.perch.held[0] != 0 {
		t.Errorf("held %v, want the piston", b.perch.held)
	}
}

// hopperRow is a row of hoppers that each click the one to the east of it.
func hopperRow(from, n int32) []BuildCell {
	var cells []BuildCell
	for x := from; x < from+n; x++ {
		cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 1, 5}, Block: "hopper", States: map[string]any{"facing_direction": int32(5)}})
	}
	return cells
}

// Each cell of a row waits for the next to stand, at most twice after its one
// retry: a row of four builds whole, and in a row of five the first gives up.
func TestBuildWaitsTwiceForASupportThatIsStillComing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		length          int32
		placed, skipped int
	}{{4, 4, 0}, {5, 4, 1}} {
		w := flatWorld(14)
		w[protocol.BlockPos{5 + c.length, 1, 5}] = "stone"
		r, cw := clickRig(t, w)
		cells := hopperRow(5, c.length)
		readBack(r, cw, w, cells, func(BuildCell) {})
		b := NewBuild(cw, r.self, BuildSpec{Cells: cells})
		if st, err := r.run(b, 4000); st != Done || err != nil {
			t.Fatalf("row of %d: %v, %v", c.length, st, err)
		}
		if rep := b.Report(); rep.Placed != c.placed || rep.SkippedState["hopper"] != c.skipped {
			t.Errorf("row of %d: report %+v", c.length, rep)
		}
	}
}

// Two cells clicked against each other have nothing to start from, so both are
// left out and the stamp goes on.
func TestBuildGivesUpOnCellsThatWaitOnEachOther(t *testing.T) {
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{
		{Pos: protocol.BlockPos{6, 3, 5}, Block: "hopper", States: map[string]any{"facing_direction": int32(5)}},
		{Pos: protocol.BlockPos{7, 3, 5}, Block: "hopper", States: map[string]any{"facing_direction": int32(4)}},
	}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if rep := b.Report(); rep.SkippedState["hopper"] != 2 {
		t.Errorf("report %+v", rep)
	}
}
