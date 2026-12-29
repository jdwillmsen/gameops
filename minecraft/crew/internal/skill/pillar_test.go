package skill

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// towerBuild is a survival unit with a column of planks to stamp, taller than
// it can reach from the ground.
func towerBuild(t *testing.T, netherrack, height int) (*rig, simWorld, *Build) {
	t.Helper()
	w := flatWorld(14)
	for x := int32(0); x < 14; x++ {
		for z := int32(0); z < 14; z++ {
			for y := int32(7); y <= 16; y++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(1, 1, 1))
	r.chest[0] = slotStack{idOakPlanks, height, 501}
	if netherrack > 0 {
		r.chest[1] = slotStack{idNetherrack, netherrack, 502}
	}
	var cells []BuildCell
	for y := int32(1); y <= int32(height); y++ {
		cells = append(cells, BuildCell{Pos: protocol.BlockPos{8, y, 8}, Block: "oak_planks"})
	}
	chest := chestPos
	j := record(t)
	return r, w, NewBuild(w, r.self, BuildSpec{Cells: cells, Materials: &chest}, WithScaffold(j))
}

func blocksOf(w simWorld, name string) int {
	n := 0
	for _, b := range w {
		if b == name {
			n++
		}
	}
	return n
}

func TestBuildStandsOnScaffoldingToPlaceHighCellsAndTakesItDown(t *testing.T) {
	t.Parallel()
	r, w, b := towerBuild(t, 16, 9)
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if rep := b.Report(); rep.Placed != 9 || rep.Pillars == 0 {
		t.Errorf("report %+v", rep)
	}
	if n := blocksOf(w, "netherrack"); n != 0 || len(b.journal.Standing(0)) != 0 {
		t.Errorf("%d netherrack left, %d recorded", n, len(b.journal.Standing(0)))
	}
}

func TestBuildSaysWhenThereIsNothingToScaffoldWith(t *testing.T) {
	t.Parallel()
	r, _, b := towerBuild(t, 0, 9)
	st, err := r.run(b, 8000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "netherrack") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestBuildTakesDownAnInterruptedPillarBeforeCarryingOn(t *testing.T) {
	t.Parallel()
	r, w, b := towerBuild(t, 32, 9)
	for i := 0; blocksOf(w, "netherrack") < 2; i++ {
		if st, err := b.Step(t.Context(), r); st != Running || i > 4000 {
			t.Fatalf("no pillar: status %v, err %v", st, err)
		}
	}
	b.Stop(r)
	b.Resume()
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if n := blocksOf(w, "netherrack"); n != 0 || b.Report().Placed != 9 {
		t.Errorf("%d netherrack left, report %+v", n, b.Report())
	}
}

func TestBuildReturnsScaffoldingThatWouldCrowdTheInventoryOut(t *testing.T) {
	t.Parallel()
	r, _, b := survivalBuild(t, 10, 10)
	b.journal = record(t)
	r.give(0, idNetherrack, 4)
	for i := 1; i < inventorySlots-2; i++ {
		r.give(i, idDirt, 1)
	}
	// Two kinds are needed and only the netherrack's slot would make a second.
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := r.have("netherrack"); n != 0 {
		t.Errorf("still carrying %d netherrack", n)
	}
}

func TestBuildCarriesOnAroundAScaffoldBlockThatCannotBeHad(t *testing.T) {
	t.Parallel()
	r, w, b := towerBuild(t, 16, 9)
	stuck := protocol.BlockPos{2, 15, 2}
	w[stuck] = "netherrack"
	if err := b.journal.Add(0, [3]int32(stuck), "netherrack"); err != nil {
		t.Fatal(err)
	}
	if st, err := r.run(b, 12000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 9 || rep.ScaffoldLeft != 1 {
		t.Errorf("report %+v", rep)
	}
}

func TestBuildKeepsARecordedBlockTheStampAsksFor(t *testing.T) {
	w := flatWorld(14)
	wanted := protocol.BlockPos{8, 1, 8}
	w[wanted] = "netherrack"
	r := newRig(t, w, feetAt(5, 1, 8))
	r.creative = true
	j := record(t, wanted)
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: wanted, Block: "netherrack"}}, Materials: &chestPos}, WithScaffold(j))
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[wanted] != "netherrack" || len(j.Standing(0)) != 0 {
		t.Errorf("cell is %q with %d recorded", w[wanted], len(j.Standing(0)))
	}
}

// Only the hotbar can be placed from mid-jump, so a pillar's blocks are all
// brought up before the first one.
func TestBuildClimbsAPillarFromASplitStack(t *testing.T) {
	t.Parallel()
	r, w, b := towerBuild(t, 0, 9)
	b.journal = record(t)
	r.give(0, idNetherrack, 1)
	r.give(20, idNetherrack, 31)
	midClimb := 0
	r.onWrite = func(pk packet.Packet) bool {
		if req, ok := pk.(*packet.ItemStackRequest); ok && blocksOf(w, "netherrack") > 0 {
			if move, ok := req.Requests[0].Actions[0].(*protocol.PlaceStackRequestAction); ok && move.Source.Slot == 20 {
				midClimb++
			}
		}
		return false
	}
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if n := blocksOf(w, "netherrack"); n != 0 || b.Report().Placed != 9 {
		t.Errorf("%d netherrack left, report %+v", n, b.Report())
	}
	if midClimb != 0 {
		t.Error("the rest of the stack was moved up after the climb had started")
	}
}

// A unit knocked off a tall pillar cannot break its top from the ground, so it
// has to climb back beside it.
func TestTeardownClimbsBackToATallPillarsTop(t *testing.T) {
	t.Parallel()
	r, w, _ := towerBuild(t, 0, 1)
	j := record(t)
	for y := int32(1); y <= 12; y++ {
		c := protocol.BlockPos{5, y, 5}
		w[c] = "netherrack"
		if err := j.Add(0, c, "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	r.give(0, idNetherrack, 32)
	if st, err := r.run(NewTeardown(w, r.self, j), 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := blocksOf(w, "netherrack"); n != 0 || len(j.Standing(0)) != 0 {
		t.Errorf("%d netherrack left, %d recorded", n, len(j.Standing(0)))
	}
}

func TestBuildTakesDownATallPillar(t *testing.T) {
	t.Parallel()
	r, w, b := towerBuild(t, 64, 16)
	if st, err := r.run(b, 20000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if n := blocksOf(w, "netherrack"); b.Report().Placed != 16 || n != 0 {
		t.Errorf("placed %d, %d netherrack left", b.Report().Placed, n)
	}
}

// The middle of a wide roof is too far from any pillar outside it, so the unit
// steps off its pillar onto the roof, and back to take the pillar down.
func TestBuildWalksOnTheStructureToAMiddleNoPillarReaches(t *testing.T) {
	t.Parallel()
	const off, side = 8, 11
	w := flatWorld(off*2 + side)
	for x := int32(0); x < off*2+side; x++ {
		for z := int32(0); z < off*2+side; z++ {
			for y := int32(7); y <= 12; y++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	w.fill("cobblestone", off, 1, off, off+side-1, 8, off+side-1)
	middle := protocol.BlockPos{off + side/2, 8, off + side/2}
	w[middle] = "air"
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(1, 1, 1))
	r.chest[0] = slotStack{idOakPlanks, 1, 501}
	r.chest[1] = slotStack{idNetherrack, 64, 502}
	cells := []BuildCell{{Pos: middle, Block: "oak_planks"}, {Pos: protocol.BlockPos{off, 1, off}, Block: "cobblestone"}}
	for x := int32(off); x < off+side; x++ {
		cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 8, off}, Block: "cobblestone"})
	}
	chest := chestPos
	b := NewBuild(w, r.self, BuildSpec{Cells: cells, Materials: &chest}, WithScaffold(record(t)))
	if st, err := r.run(b, 20000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if w[middle] != "oak_planks" || blocksOf(w, "netherrack") != 0 {
		t.Errorf("middle %q, %d netherrack left", w[middle], blocksOf(w, "netherrack"))
	}
}

// Ledges nothing walks up to rank above the ground for the cells they reach,
// and must not use up the searches for a base that can be walked to.
func TestAPillarBaseOnTheGroundIsFoundPastUnreachableLedges(t *testing.T) {
	w := flatWorld(14)
	w.fill("cobblestone", 3, 7, 3, 9, 7, 9)
	var found []pillarChoice
	for x := int32(3); x <= 9; x++ {
		for z := int32(3); z <= 9; z++ {
			found = append(found, pillarChoice{base: protocol.BlockPos{x, 8, z}, height: 1, cells: []int{0, 1}})
		}
	}
	ground := protocol.BlockPos{1, 1, 2}
	found = append(found, pillarChoice{base: ground, height: 7, cells: []int{0}})
	s := newPillarSearch(found, nil)
	var c pillarChoice
	var ok, over bool
	for !over {
		c, ok, over = s.step(w, act.Pose{Feet: feetAt(1, 1, 1), OnGround: true}, nil)
	}
	if !ok || c.base != ground {
		t.Fatalf("chose %v, %v; want the base on the ground", c.base, ok)
	}
}

// A walk from a pillar's top could climb onto the structure and leave the
// pillar impossible to take down underfoot.
func TestAPerchedUnitDoesNotWalkToACell(t *testing.T) {
	r, _, b := towerBuild(t, 0, 9)
	b.stage, b.cur = bsApproach, 8
	b.perch = &perch{base: protocol.BlockPos{1, 1, 1}, up: true}
	before := r.Actuator.Pose().Feet
	b.approach(r)
	if len(b.perch.held) != 1 || r.Actuator.Pose().Feet != before || b.nav != nil {
		t.Errorf("held %v, nav %v", b.perch.held, b.nav)
	}
}

// A block that cannot be broken in a cell is named before anything is placed.
func TestBuildNamesAnUnbreakableBlockBeforeStarting(t *testing.T) {
	for _, dry := range []bool{true, false} {
		r, w, b := towerBuild(t, 0, 3)
		w[protocol.BlockPos{8, 2, 8}] = "light_block_15"
		b.spec.DryRun = dry
		st, err := r.run(b, 2000)
		if rep := b.Report(); rep.Unbreakable["light_block_15"] != 1 || rep.Placed != 0 {
			t.Errorf("dry %v: report %+v", dry, rep)
		}
		if dry && st != Done {
			t.Errorf("dry run: %v, %v", st, err)
		}
		if !dry && (st != Failed || !strings.Contains(err.Error(), "light_block_15 (1)")) {
			t.Errorf("start: %v, %v", st, err)
		}
	}
}

// A unit never comes to rest exactly on the middle of its pillar, and a cell the
// pillar was chosen for has to stay within its reach from where it did: to read
// it and to place in it.
func TestAPerchedUnitReachesACellFromOffTheMiddleOfItsPillar(t *testing.T) {
	w := flatWorld(14)
	cell := protocol.BlockPos{3, 3, 7}
	w[protocol.BlockPos{3, 2, 7}] = "stone"
	feet := feetAt(3, 1, 3).Sub(mgl32.Vec3{0, 0, 0.03})
	r := newRig(t, w, feet)
	r.give(0, idOakPlanks, 1)
	if off := centre(cell).Sub(eyeOf(feet)).Len(); off <= perchReach || off > placeReach {
		t.Fatalf("the cell is %.3f away, not between %.3f and %.3f", off, perchReach, placeReach)
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: cell, Block: "oak_planks"}}})
	b.perch = &perch{base: cellOf(feet), up: true}
	b.stage = bsApproach
	b.approach(r)
	if len(b.perch.held) != 0 || !b.approached {
		t.Fatalf("held %v, approached %v", b.perch.held, b.approached)
	}
	b.stage = bsPlace
	for i := 0; i < 100 && b.stage == bsPlace; i++ {
		if o := b.placeCell(r); o.st == Failed {
			t.Fatal(o.err)
		}
	}
	if w[cell] != "oak_planks" || len(b.perch.held) != 0 {
		t.Errorf("cell holds %q, held %v", w[cell], b.perch.held)
	}
}

// Arriving is judged by distance, so it can happen in the air, where only more
// input brings the unit down.
func TestAPillarWalkThatArrivesInTheAirKeepsSendingInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		pose act.Pose
	}{
		{"in the air", act.Pose{Feet: feetAt(3, 1.25, 3)}},
		// The climber takes whatever cell the unit is in, so one still sliding
		// is not handed over to it.
		{"still sliding", act.Pose{Feet: feetAt(3, 1, 3), OnGround: true, Carry: mgl32.Vec2{0, 0.2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := flatWorld(14)
			r := newRig(t, w, tc.pose.Feet)
			r.Actuator = act.New(r, 1, tc.pose, path.NewSolid(w))
			b := NewBuild(w, r.self, BuildSpec{}, WithScaffold(record(t)))
			b.stage, b.perch = bsScaffoldWalk, &perch{base: protocol.BlockPos{3, 1, 3}, height: 2, block: "netherrack"}
			o := b.scaffoldWalk(r)
			if o.st != Running || o.again || r.ticks != 1 || b.stage != bsScaffoldWalk {
				t.Errorf("outcome %+v, %d inputs, stage %d", o, r.ticks, b.stage)
			}
		})
	}
}

// Nothing can be walked to from part way up a ladder, so a unit hanging there
// comes down before it chooses a pillar.
func TestAUnitOnALadderSlidesDownBeforeChoosingAPillar(t *testing.T) {
	w := flatWorld(14)
	w.fill("air", 0, 7, 0, 13, 20, 13)
	w.fill("cobblestone", 7, 1, 8, 7, 12, 8)
	w.fill("ladder", 7, 1, 7, 7, 12, 7)
	cell := protocol.BlockPos{7, 14, 8}
	pose := act.Pose{Feet: feetAt(7, 8, 7)}
	r := newRig(t, w, pose.Feet)
	r.Actuator = act.New(r, 1, pose, path.NewSolid(w))
	r.Actuator.ItemNames(itemTable)
	// The cell on the ground sets how low a pillar may start.
	cells := []BuildCell{{Pos: cell, Block: "oak_planks"}, {Pos: protocol.BlockPos{7, 1, 8}, Block: "cobblestone"}}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells}, WithScaffold(record(t)))
	b.stage, b.cur, b.tried[0] = bsApproach, 0, true
	for i := 0; b.perch == nil; i++ {
		if st, err := b.Step(t.Context(), r); st != Running || i > 400 {
			t.Fatalf("status %v, err %v, feet %v", st, err, r.Pose().Feet)
		}
	}
	if !r.Pose().OnGround {
		t.Errorf("chose a pillar with the feet at %v", r.Pose().Feet)
	}
}
