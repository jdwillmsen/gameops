package skill

import (
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// shelfBuild is a shelf too high to step onto, with a hole in it too far in to
// be reached from the ground, and a stamp whose first cell is in that hole. The
// step up is placed after it. ground is the height of the floor, and the unit
// stands on it.
func shelfBuild(t *testing.T, ground int32, more ...BuildCell) (*rig, simWorld, []BuildCell) {
	t.Helper()
	w := simWorld{}
	w.fill("dirt", 0, ground, 0, 17, ground, 17)
	w.fill("air", 0, ground+1, 0, 17, ground+6, 17)
	w.fill("stone", 7, ground+1, 0, 17, ground+2, 10)
	w.fill("air", 12, ground+1, 5, 12, ground+2, 5)
	w[protocol.BlockPos{2, ground + 1, 15}] = "stone"
	r := creativeRig(t, w, 1, float32(ground+1), 1)
	at := func(x, y, z int32, block string) BuildCell {
		return BuildCell{Pos: protocol.BlockPos{x, ground + y, z}, Block: block}
	}
	cells := []BuildCell{at(12, 1, 5, "glass")}
	for _, c := range more {
		c.Pos[1] += ground
		cells = append(cells, c)
	}
	return r, w, cells
}

func stamped(t *testing.T, r *rig, w simWorld, b *Build, cells []BuildCell) {
	t.Helper()
	if st, err := r.run(b, 6000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	for _, c := range cells {
		if w[c.Pos] != c.Block {
			t.Errorf("a %s cell holds %q", c.Block, w[c.Pos])
		}
	}
}

func shelfCell(x, y, z int32, block string) BuildCell {
	return BuildCell{Pos: protocol.BlockPos{x, y, z}, Block: block}
}

// A cell put off for want of a way to it can have one for only part of the
// stamp, so it is tried again as the build rises past it, not only at the end.
// Worlds reach below zero, so the height the build has reached does too.
func TestBuildReturnsToAnUnreachedCellBeforeTheWayToItCloses(t *testing.T) {
	for name, ground := range map[string]int32{"above zero": 0, "below zero": -60} {
		t.Run(name, func(t *testing.T) {
			r, w, cells := shelfBuild(t, ground,
				shelfCell(6, 1, 5, "oak_planks"),
				shelfCell(2, 2, 15, "oak_planks"),
				// Takes the headroom over the step, which closes the way up.
				shelfCell(6, 3, 5, "oak_planks"))
			w[protocol.BlockPos{6, ground + 3, 4}] = "stone"
			stamped(t, r, w, NewBuild(w, r.self, BuildSpec{Cells: cells}), cells)
		})
	}
}

// The first try back comes before the step is there.
func TestBuildLosesNothingByAnEarlyRetryThatIsRefused(t *testing.T) {
	r, w, cells := shelfBuild(t, -60,
		shelfCell(2, 2, 15, "oak_planks"),
		shelfCell(6, 1, 5, "oak_planks"),
		shelfCell(2, 3, 15, "oak_planks"),
		shelfCell(6, 3, 5, "oak_planks"))
	w[protocol.BlockPos{6, -57, 4}] = "stone"
	stamped(t, r, w, NewBuild(w, r.self, BuildSpec{Cells: cells}), cells)
}

func TestBuildResumedDuringAnEarlyRetryStillHasItsLastTry(t *testing.T) {
	r, w, cells := shelfBuild(t, -60,
		shelfCell(6, 1, 5, "oak_planks"),
		shelfCell(2, 2, 15, "oak_planks"))
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	step := func(until func() bool) {
		for i := 0; !until(); i++ {
			if st, err := b.Step(t.Context(), r); st != Running || i > 4000 {
				t.Fatalf("status %v, err %v", st, err)
			}
		}
	}
	step(func() bool { return b.early && b.place != nil })
	w[cells[1].Pos] = "air"
	b.Resume()
	step(func() bool { return slices.Contains(b.deferred, 0) })
	w[cells[1].Pos] = cells[1].Block
	stamped(t, r, w, b, cells)
}

// earlyTry is a build part way through trying a cell again ahead of its turn.
func earlyTry(t *testing.T, w simWorld, self *rig, cells ...BuildCell) *Build {
	t.Helper()
	b := NewBuild(w, self.self, BuildSpec{Cells: cells})
	b.cur, b.early, b.tried[0], b.approached = 0, true, true, true
	return b
}

func TestAnEarlyRetryOfAClickedCellWithoutSupportSpendsNothing(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	cell := BuildCell{Pos: protocol.BlockPos{3, 1, 1}, Block: "ladder", States: map[string]any{"facing_direction": 2}}
	recipe, ok := tableRecipe(cell)
	if !ok {
		t.Fatal("no recipe for a ladder")
	}
	b := earlyTry(t, w, r, cell)
	b.clickCell(r, cell, recipe)
	if len(b.rep.SkippedState) != 0 || len(b.waits) != 0 || !slices.Equal(b.deferred, []int{0}) {
		t.Errorf("skipped %v, waits %v, deferred %v", b.rep.SkippedState, b.waits, b.deferred)
	}
}

func TestAnEarlyRetryOfOpenWaterKeepsTheCell(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	cell := BuildCell{Pos: protocol.BlockPos{3, 2, 1}, Block: "water"}
	r.goCreative()
	b := earlyTry(t, w, r, cell)
	if !b.judgeWater(cell) || b.rep.Uncontained != 0 || !slices.Equal(b.deferred, []int{0}) {
		t.Errorf("uncontained %d, deferred %v", b.rep.Uncontained, b.deferred)
	}
}

func TestARefusedEarlyRetryKeepsDoorsAheadOfWater(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Block: "water"}, {Block: "wooden_door"}, {Block: "stone"}}})
	for _, i := range []int{0, 1, 2} {
		b.cur = i
		b.putBack()
	}
	if !slices.Equal(b.deferred, []int{2, 1, 0}) {
		t.Errorf("deferred %v", b.deferred)
	}
}

// A cell put off for want of a way to it has not yet waited for a support, so
// one that is missing when it is next tried does not fail the stamp.
func TestACellPutOffForReachStillWaitsOnceForItsSupport(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Block: "stone"}}})
	b.giveUp(r, errReach)
	if o := b.giveUp(r, act.ErrNoSupport); o.st == Failed || !slices.Equal(b.deferred, []int{0, 0}) {
		t.Fatalf("status %v, deferred %v", o.st, b.deferred)
	}
	if o := b.giveUp(r, act.ErrNoSupport); o.st != Failed {
		t.Errorf("a second wait for a support ended %v", o.st)
	}
}

func TestARefusedEarlyRetryDoesNotSpendTheCellsTurnBehindTheOthers(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	b := earlyTry(t, w, r, planks(protocol.BlockPos{3, 1, 1}, protocol.BlockPos{5, 1, 1})...)
	b.queue = []int{1}
	b.giveUp(r, errUnconfirmed)
	if b.stage != bsPick || !slices.Equal(b.deferred, []int{0}) {
		t.Fatalf("early: stage %v, deferred %v", b.stage, b.deferred)
	}
	b.cur, b.early, b.deferred = 0, false, nil
	b.giveUp(r, errUnconfirmed)
	if b.stage != bsPick || !slices.Equal(b.deferred, []int{0}) {
		t.Errorf("in its turn: stage %v, deferred %v", b.stage, b.deferred)
	}
	b.cur, b.deferred = 0, nil
	b.giveUp(r, errUnconfirmed)
	if b.stage != bsWait || len(b.deferred) != 0 {
		t.Errorf("after that: stage %v, deferred %v", b.stage, b.deferred)
	}
}
