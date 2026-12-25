package skill

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

// pool is a floored 3x3 with the water at its middle, the water listed first.
func pool() (cells []BuildCell, water protocol.BlockPos) {
	water = protocol.BlockPos{6, 1, 6}
	cells = []BuildCell{{Pos: water, Block: "water"}}
	for x := int32(5); x <= 7; x++ {
		for z := int32(5); z <= 7; z++ {
			if x != 6 || z != 6 {
				cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 1, z}, Block: "stone"})
			}
		}
	}
	return cells, water
}

func buildWater(t *testing.T, w simWorld, cells []BuildCell) (*Build, []protocol.BlockPos) {
	t.Helper()
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	var order []protocol.BlockPos
	r.onPlaced = func(_ *protocol.UseItemTransactionData, p protocol.BlockPos, _ float32) {
		order = append(order, p)
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	return b, order
}

func TestBuildPoursWaterAfterWhatHoldsIt(t *testing.T) {
	w := flatWorld(14)
	for x := int32(5); x <= 7; x++ {
		for z := int32(5); z <= 7; z++ {
			w[protocol.BlockPos{x, 0, z}] = "dirt"
		}
	}
	cells, water := pool()
	b, order := buildWater(t, w, cells)
	if w[water] != "water" || order[len(order)-1] != water {
		t.Errorf("placed in order %v, report %+v", order, b.Report())
	}
}

func TestBuildLeavesWaterThatWouldRunOut(t *testing.T) {
	for name, wall := range map[string]string{
		"a wall the unit could not place": "no_such_item",
		"a wall water soaks into":         "oak_stairs",
	} {
		w := flatWorld(14)
		for x := int32(5); x <= 7; x++ {
			for z := int32(5); z <= 7; z++ {
				w[protocol.BlockPos{x, 0, z}] = "dirt"
			}
		}
		cells, water := pool()
		cells[2].Block = wall
		b, _ := buildWater(t, w, cells)
		if w[water] == "water" || b.Report().Uncontained != 1 {
			t.Errorf("%s: %q, report %+v", name, w[water], b.Report())
		}
	}
}

// The water of two cells runs as one, so a gap by either leaves both dry.
func TestBuildLeavesEveryCellOfAnOpenPool(t *testing.T) {
	w := flatWorld(14)
	cells := []BuildCell{
		{Pos: protocol.BlockPos{5, 1, 5}, Block: "water"},
		{Pos: protocol.BlockPos{6, 1, 5}, Block: "water"},
	}
	for x := int32(4); x <= 7; x++ {
		w[protocol.BlockPos{x, 0, 5}] = "dirt"
		w[protocol.BlockPos{x, 1, 4}] = "stone"
		w[protocol.BlockPos{x, 1, 6}] = "stone"
	}
	w[protocol.BlockPos{4, 1, 5}] = "stone"
	b, order := buildWater(t, w, cells)
	if len(order) != 0 || b.Report().Uncontained != 2 {
		t.Errorf("placed %v, report %+v", order, b.Report())
	}
}

func TestBuildHoldsDoorsAheadOfWater(t *testing.T) {
	b := &Build{spec: BuildSpec{Cells: []BuildCell{{Block: "water"}, {Block: "stone"}, {Block: "iron_door"}}}, queue: []int{0, 1, 2}}
	b.holdLast()
	if !slices.Equal(b.queue, []int{1}) || !slices.Equal(b.last, []int{2, 0}) {
		t.Errorf("queue %v, last %v", b.queue, b.last)
	}
}

type depthSim struct {
	simWorld
	depth int32
}

func (s depthSim) State(p protocol.BlockPos) (string, map[string]any, bool) {
	n, known := s.Block(p)
	return n, map[string]any{"liquid_depth": s.depth}, known
}

func TestFlowingWaterIsNotAPlannedSource(t *testing.T) {
	at := protocol.BlockPos{5, 1, 5}
	w := flatWorld(14)
	w[at] = "water"
	for depth, want := range map[int32]bool{0: true, 3: false} {
		b := &Build{world: depthSim{w, depth}}
		if got := b.matches(BuildCell{Pos: at, Block: "water"}); got != want {
			t.Errorf("depth %d: %v, want %v", depth, got, want)
		}
	}
}

func TestBuildLeavesWaterWithACarriedBucket(t *testing.T) {
	w := flatWorld(14)
	r := newRig(t, w, feetAt(1, 1, 1))
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{5, 1, 5}, Block: "water"}}, DryRun: true})
	if st, err := r.run(b, 100); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if rep := b.Report(); rep.SkippedItem["water"] != 1 || rep.ToPlace != 0 {
		t.Errorf("report %+v", rep)
	}
}

func TestBuildLeavesTheGroundWhereWaterWouldRunOut(t *testing.T) {
	at := protocol.BlockPos{5, 1, 5}
	w := flatWorld(14)
	w[at] = "dirt"
	b, _ := buildWater(t, w, []BuildCell{{Pos: at, Block: "water"}})
	if w[at] != "dirt" || b.Report().Uncontained != 1 || b.Report().Cleared != 0 {
		t.Errorf("%q, report %+v", w[at], b.Report())
	}
}

func TestScaffoldingDoesNotHoldWater(t *testing.T) {
	cells, water := pool()
	w := flatWorld(14)
	w[protocol.BlockPos{6, 0, 6}] = "dirt"
	for _, c := range cells[1:] {
		w[c.Pos] = "netherrack"
	}
	j, err := scaffold.Open(filepath.Join(t.TempDir(), "unit.json"))
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld("w")
	r := creativeRig(t, w, 1, 1, 1)
	b := &Build{world: w, self: r.self, journal: j, spec: BuildSpec{Cells: cells}}
	if !b.contained(water) {
		t.Fatal("a walled cell is not contained")
	}
	if err := j.Add(r.self().Dimension, [3]int32{6, 1, 5}, "netherrack"); err != nil {
		t.Fatal(err)
	}
	if b.contained(water) {
		t.Error("contained by a scaffold block")
	}
}

// The middle of a pool has nothing to click until the water round it is in.
func TestWaterWithNothingToClickWaitsOneTurn(t *testing.T) {
	at := protocol.BlockPos{6, 3, 6}
	cells := []BuildCell{{Pos: at, Block: "water"}}
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	b := &Build{world: w, self: r.self, spec: BuildSpec{Cells: cells}, tried: map[int]bool{}}
	if !b.judgeWater(cells[0]) || !slices.Equal(b.deferred, []int{0}) || b.rep.Uncontained != 0 {
		t.Fatalf("deferred %v, report %+v", b.deferred, b.rep)
	}
	if !b.judgeWater(cells[0]) || b.rep.Uncontained != 1 {
		t.Errorf("report %+v", b.rep)
	}
}

func TestPouredWaterIsWaitedForUntilItIsASource(t *testing.T) {
	at := protocol.BlockPos{5, 1, 5}
	w := flatWorld(14)
	w[at] = "water"
	r := creativeRig(t, w, 1, 1, 1)
	// A long walk off the cell leaves its own count high.
	b := &Build{world: depthSim{w, 3}, self: r.self, spec: BuildSpec{Cells: []BuildCell{{Pos: at, Block: "water"}}},
		tried: map[int]bool{}, settling: confirmTicks}
	if o := b.confirmSource(r, b.cell()); o.st != Running || o.again {
		t.Fatalf("gave up at once: %+v", o)
	}
	b.world = depthSim{w, 0}
	if b.confirmSource(r, b.cell()); b.rep.Placed != 1 {
		t.Errorf("report %+v", b.rep)
	}
}

// Taking a pillar down re-sorts what is left by blueprint order, which lists
// this water ahead of the door.
func TestAbandoningAPillarKeepsTheDoorAheadOfTheWater(t *testing.T) {
	b := &Build{spec: BuildSpec{Cells: []BuildCell{{Block: "water"}, {Block: "iron_door"}, {Block: "stone"}}},
		queue: []int{1, 0}, perch: &perch{up: true, held: []int{2}}, stage: bsPick}
	b.abandonPerch()
	if !slices.Equal(b.queue, []int{2}) || !slices.Equal(b.last, []int{1, 0}) {
		t.Errorf("queue %v, last %v", b.queue, b.last)
	}
}
