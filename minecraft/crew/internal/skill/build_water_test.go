package skill

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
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

// watchPours reports every pour made with the unit's body in a water cell of
// the plan: water poured beside it runs over it.
func watchPours(t *testing.T, r *rig, w simWorld, cells []BuildCell) *int {
	t.Helper()
	pours := new(int)
	next := r.onPlaced
	r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		if w[at] == "water" {
			*pours++
			for _, c := range cells {
				if c.Block == "water" && bodyIn(r.Pose().Feet, c.Pos) {
					t.Errorf("poured %v with the feet at %v, in the water cell %v", at, r.Pose().Feet, c.Pos)
					break
				}
			}
		}
		if next != nil {
			next(u, at, yaw)
		}
	}
	return pours
}

// channel is a walled trench along x, its water listed from the far end.
func channel(w simWorld) []BuildCell {
	var walls, water []BuildCell
	wall := func(x, z int32) {
		p := protocol.BlockPos{x, 1, z}
		w[p] = "stone"
		walls = append(walls, BuildCell{Pos: p, Block: "stone"})
	}
	for x := int32(13); x >= 6; x-- {
		water = append(water, BuildCell{Pos: protocol.BlockPos{x, 1, 9}, Block: "water"})
		wall(x, 8)
		wall(x, 10)
	}
	wall(5, 9)
	wall(14, 9)
	return append(walls, water...)
}

func TestBuildPoursFromOutsideTheWater(t *testing.T) {
	// From inside the trench, and from too far away to pour where it stands:
	// the nearest place to walk to is then in the trench.
	for name, feet := range map[string][3]float32{"standing in it": {11, 1, 9}, "far off": {0, 1, 9}} {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(22)
			w.fill("air", 0, 1, 0, 21, 4, 21)
			cells := channel(w)
			r := creativeRig(t, w, feet[0], feet[1], feet[2])
			r.goCreative()
			pours := watchPours(t, r, w, cells)
			b := NewBuild(w, r.self, BuildSpec{Cells: cells})
			if st, err := r.run(b, 8000); st != Done || err != nil || *pours != 8 {
				t.Fatalf("%v, %v, %d pours, %+v", st, err, *pours, b.Report())
			}
		})
	}
}

// From a pillar the unit does not walk, so what it can reach it pours.
func TestBuildPoursFromAPillarAtFullReach(t *testing.T) {
	w := flatWorld(14)
	w.fill("air", 0, 1, 0, 13, 4, 13)
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	cell := BuildCell{Pos: protocol.BlockPos{5, 1, 5}, Block: "water"}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{cell}})
	// Past what a walk stops at, and still within reach.
	feet := feetAt(5, 1, 5).Add(mgl32.Vec3{placeReach - arriveSlack/2, -0.62, 0})
	if !b.inTheWay(cell, feet) {
		t.Error("a unit on the ground poured from where its own walk would start")
	}
	b.perch = &perch{up: true}
	if b.inTheWay(cell, feet) {
		t.Error("a unit on a pillar would not pour within its reach")
	}
}

// The spot to pour from is judged on the shapes the world really has.
func TestBuildKeepsStatesWhereWaterIsToGo(t *testing.T) {
	water, slab := protocol.BlockPos{5, 1, 5}, protocol.BlockPos{6, 1, 5}
	top := map[string]any{"minecraft:vertical_half": "top"}
	w := dry{clickWorld{simWorld{water: "air", slab: "oak_slab"}, map[protocol.BlockPos]map[string]any{slab: top}}, map[protocol.BlockPos]bool{water: true}}
	if name, props, _ := w.State(slab); name != "oak_slab" || props["minecraft:vertical_half"] != "top" {
		t.Errorf("slab read as %s %v", name, props)
	}
	if name, _, _ := w.State(water); name != "water" {
		t.Errorf("water cell read as %s", name)
	}
}

// square is a pool side cells across and one deep, its walls listed first and
// standing walls high where they are already in the world.
func square(w simWorld, side, standing int32) []BuildCell {
	var walls, water []BuildCell
	for x := int32(0); x <= side+1; x++ {
		for z := int32(0); z <= side+1; z++ {
			p := protocol.BlockPos{5 + x, 1, 5 + z}
			if x > 0 && x <= side && z > 0 && z <= side {
				water = append(water, BuildCell{Pos: p, Block: "water"})
				continue
			}
			walls = append(walls, BuildCell{Pos: p, Block: "stone"})
			for y := int32(0); y < standing; y++ {
				w[protocol.BlockPos{p.X(), 1 + y, p.Z()}] = "stone"
			}
		}
	}
	return append(walls, water...)
}

// The middle of a wide pool is out of reach from any dry ground, and only such
// a cell is poured from the water.
func TestBuildPoursAWidePool(t *testing.T) {
	for _, side := range []int32{7, 13} {
		t.Run(fmt.Sprint(side), func(t *testing.T) {
			w := flatWorld(side + 12)
			w.fill("air", 0, 1, 0, side+11, 4, side+11)
			cells := square(w, side, 0)
			r := creativeRig(t, w, 1, 1, 1)
			r.goCreative()
			b := NewBuild(w, r.self, BuildSpec{Cells: cells})
			r.onPlaced = func(_ *protocol.UseItemTransactionData, at protocol.BlockPos, _ float32) {
				if w[at] != "water" {
					return
				}
				for p := range b.pool() {
					if !bodyIn(r.Pose().Feet, p) {
						continue
					}
					if spot, ok := standNear(dry{w, b.pool()}, at, r.Pose(), stepOffApart); ok {
						t.Errorf("poured %v from the water with %v to pour from", at, spot)
					}
					return
				}
			}
			if st, err := r.run(b, 40000); st != Done || err != nil || b.Report().Placed != len(cells) {
				t.Fatalf("%v, %v, %+v", st, err, b.Report())
			}
		})
	}
}

// Ground beyond thick, high walls is dry and within reach, and there is no way
// to it. The far end of the trench has a sill and a dry step behind it.
func TestBuildPoursWhereTheDrySpotCannotBeWalkedTo(t *testing.T) {
	w := flatWorld(18)
	w.fill("air", 0, 1, 0, 17, 6, 17)
	w.fill("stone", 4, 1, 6, 14, 3, 10)
	w.fill("air", 6, 1, 8, 12, 3, 8)
	w[protocol.BlockPos{11, 1, 8}] = "stone"
	var cells []BuildCell
	for x := int32(6); x <= 10; x++ {
		cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 1, 8}, Block: "water"})
	}
	r := creativeRig(t, w, 8, 1, 8)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 8000); st != Done || err != nil || b.Report().Placed != len(cells) {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
}

// The only dry ground beside a raised pool is a drop the unit cannot climb
// back up.
func TestBuildPoursARaisedPool(t *testing.T) {
	const long, wide = 9, 8
	w := flatWorld(30)
	w.fill("air", 0, 1, 0, 29, 6, 29)
	var solid, water []BuildCell
	for y := int32(1); y <= 2; y++ {
		for x := int32(8); x <= 9+long; x++ {
			for z := int32(8); z <= 9+wide; z++ {
				p := protocol.BlockPos{x, y, z}
				if y == 2 && x > 8 && x < 9+long && z > 8 && z < 9+wide {
					water = append(water, BuildCell{Pos: p, Block: "water"})
					continue
				}
				solid = append(solid, BuildCell{Pos: p, Block: "stone"})
			}
		}
	}
	cells := append(solid, water...)
	r := creativeRig(t, w, 22, 1, 14)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 40000); st != Done || err != nil || b.Report().Placed != len(cells) {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
}

// An island is dry ground until the water round it is in, and then there is no
// way off it.
func TestBuildPoursRoundIslands(t *testing.T) {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 6, 23)
	islands := map[protocol.BlockPos]bool{{9, 1, 9}: true, {11, 1, 11}: true}
	var solid, water []BuildCell
	for x := int32(8); x <= 13; x++ {
		for z := int32(8); z <= 16; z++ {
			p := protocol.BlockPos{x, 1, z}
			if x > 8 && x < 13 && z > 8 && z < 16 && !islands[p] {
				water = append(water, BuildCell{Pos: p, Block: "water"})
				continue
			}
			solid = append(solid, BuildCell{Pos: p, Block: "stone"})
			w[p] = "stone"
		}
	}
	cells := append(solid, water...)
	r := creativeRig(t, w, 3, 1, 3)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 20000); st != Done || err != nil {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
}

// A ledge two up can be dropped from and not climbed to.
func TestBuildPicksNoDrySpotItCannotClimbTo(t *testing.T) {
	w := flatWorld(18)
	w.fill("air", 0, 1, 0, 17, 6, 17)
	w.fill("stone", 2, 1, 2, 14, 2, 14)
	w.fill("air", 8, 1, 8, 8, 2, 8)
	r := creativeRig(t, w, 8, 1, 8)
	r.goCreative()
	cell := BuildCell{Pos: protocol.BlockPos{8, 1, 8}, Block: "water"}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{cell}})
	if spot, ok := b.dryStand(cell, r.Pose()); ok {
		t.Errorf("picked %v from the bottom of the pit", spot)
	}
}

// Once it must wade, a unit pours from wherever its body is clear of the cell,
// rather than walk to another wet spot first.
func TestBuildWadingPoursFromWhereItStands(t *testing.T) {
	w := flatWorld(14)
	w.fill("air", 0, 1, 0, 13, 4, 13)
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	cell := BuildCell{Pos: protocol.BlockPos{5, 1, 5}, Block: "water"}
	beside := BuildCell{Pos: protocol.BlockPos{6, 1, 5}, Block: "water"}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{cell, beside}})
	b.wade = true
	if b.inTheWay(cell, feetAt(6, 1, 5)) {
		t.Error("a wading unit would not pour from the water beside the cell")
	}
	if !b.inTheWay(cell, feetAt(5, 1, 5)) {
		t.Error("a wading unit poured into its own body")
	}
}

// With wet ground tried as well and nothing to walk to, the build still ends.
func TestBuildGivesUpAPourItCannotStandFor(t *testing.T) {
	w := flatWorld(14)
	w.fill("air", 0, 1, 0, 13, 6, 13)
	cells := square(w, 3, 3)
	r := creativeRig(t, w, 7, 1, 7)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	if st, err := r.run(b, 8000); st != Failed || !errors.Is(err, errReach) {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
}
