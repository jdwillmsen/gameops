package skill

import (
	"context"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// openedAt takes a column out of a wall on the given tick, as another unit or
// a player might.
type openedAt struct {
	*Build
	w          simWorld
	tick, open int
}

func (s *openedAt) Step(ctx context.Context, a Actuator) (Status, error) {
	if s.tick++; s.tick == s.open {
		s.w.fill("air", 13, 1, 20, 13, 3, 20)
	}
	return s.Build.Step(ctx, a)
}

// A cell walled off while its walk is searched, and opened before the build
// has given up on it, is built: a remembered dead walk is not a last word.
func TestBuildLooksAgainBeforeGivingACellUpFromMemory(t *testing.T) {
	t.Parallel()
	for _, open := range []int{1, 4, 8, 12} {
		w := flatWorld(60)
		w.fill("stone", 13, 1, 13, 27, 3, 27)
		w.fill("air", 14, 1, 14, 26, 3, 26)
		r := creativeRig(t, w, 2, 1, 20)
		r.goCreative()
		cell := protocol.BlockPos{20, 1, 20}
		b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: cell, Block: "oak_planks"}}})
		if st, err := r.run(&openedAt{Build: b, w: w, open: open}, 4000); st != Done || err != nil || w[cell] != "oak_planks" {
			t.Errorf("opened at tick %d: status %v, err %v", open, st, err)
		}
	}
}

// outOfWalking are pillar bases on a slab in mid-air, which nothing walks to.
func outOfWalking() (simWorld, []pillarChoice) {
	w := flatWorld(60)
	w.fill("air", 0, 7, 0, 59, 10, 59)
	w.fill("cobblestone", 30, 7, 30, 36, 7, 36)
	var found []pillarChoice
	for x := int32(30); x < 36; x++ {
		found = append(found, pillarChoice{base: protocol.BlockPos{x, 8, 33}, height: 1})
	}
	return w, found
}

// searchSteps is how many calls a search takes with the unit where feet says.
func searchSteps(w simWorld, found []pillarChoice, feet func(int) mgl32.Vec3) int {
	s := newPillarSearch(found, nil)
	for i := 1; i <= 2000; i++ {
		if _, _, over := s.step(w, act.Pose{Feet: feet(i), OnGround: true}, nil); over {
			return i
		}
	}
	return 0
}

// Six bases that cannot be walked to are six searches of eight slices, and a
// call spends no more than one slice.
func TestAPillarSearchSpendsOneSliceACall(t *testing.T) {
	w, found := outOfWalking()
	if n := searchSteps(w, found, func(int) mgl32.Vec3 { return feetAt(1, 1, 1) }); n < 6*8 {
		t.Errorf("over after %d calls", n)
	}
}

// A unit that keeps being moved restarts the search only so often.
func TestAPillarSearchForAUnitKeptMovingEnds(t *testing.T) {
	w, found := outOfWalking()
	n := searchSteps(w, found, func(i int) mgl32.Vec3 { return feetAt(float32(1+2*(i/4%2)), 1, 1) })
	if n == 0 || n > 20 {
		t.Errorf("over after %d calls", n)
	}
}

// Waiting in a cobweb costs more than a late tick, as it does a walk.
func TestAPillarSearchFromACobwebEndsAtOnce(t *testing.T) {
	w, found := outOfWalking()
	w[protocol.BlockPos{1, 1, 1}] = "web"
	if n := searchSteps(w, found, func(int) mgl32.Vec3 { return feetAt(1, 1, 1) }); n != 1 {
		t.Errorf("over after %d calls", n)
	}
}

// Each cell set aside costs a look round, so only a few are between two inputs.
func TestBuildSetsAsideFewCellsATick(t *testing.T) {
	w := flatWorld(60)
	w.fill("stone", 13, 1, 13, 27, 3, 27)
	w.fill("air", 14, 1, 14, 26, 3, 26)
	r := creativeRig(t, w, 2, 1, 20)
	r.goCreative()
	var cells []BuildCell
	for x := int32(18); x < 23; x++ {
		for z := int32(18); z < 23; z++ {
			cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 1, z}, Block: "oak_planks"})
		}
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	most := 0
	for range 4000 {
		before := slices.Clone(b.deferred)
		st, _ := b.Step(context.Background(), r)
		most = max(most, appended(before, b.deferred))
		if st != Running {
			break
		}
	}
	if most != 4 {
		t.Errorf("set aside %d cells in one tick, want 4", most)
	}
}

// A build stopped partway through looking for a pillar, as for a fight or a
// cancel, drops the search, looks again when resumed and finishes.
func TestBuildResumesAfterBeingStoppedWhileLookingForAPillar(t *testing.T) {
	w := flatWorld(60)
	w.fill("air", 0, 7, 0, 59, 16, 59)
	w.fill("stone", 13, 1, 13, 27, 3, 27)
	w.fill("air", 14, 1, 14, 26, 3, 26)
	w.fill("stone", 20, 1, 20, 20, 5, 20)
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(2, 1, 20))
	r.chest[0] = slotStack{idOakPlanks, 1, 501}
	r.chest[1] = slotStack{idNetherrack, 64, 502}
	chest := chestPos
	cell := protocol.BlockPos{20, 6, 20}
	// The first cell is already there, and puts the ground within the levels a
	// pillar may start from.
	cells := []BuildCell{{Pos: protocol.BlockPos{20, 1, 20}, Block: "stone"}, {Pos: cell, Block: "oak_planks"}}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells, Materials: &chest}, WithScaffold(record(t)))
	stopped := false
	for range 20000 {
		st, err := b.Step(context.Background(), r)
		if st != Running {
			if !stopped || st != Done || w[cell] != "oak_planks" || w.count("netherrack") != 0 {
				t.Fatalf("stopped %v: %v, %v, %+v", stopped, st, err, b.Report())
			}
			return
		}
		if !stopped && b.search != nil && b.search.planner != nil {
			stopped = true
			b.Stop(r)
			b.Resume()
			if b.search != nil || b.stage == bsPillarPlan {
				t.Fatal("the search outlived the stop")
			}
			w.fill("air", 13, 1, 13, 13, 3, 27)
		}
	}
	t.Fatalf("still running at stage %d", b.stage)
}

// appended is how many cells a step set aside. The deferred cells are kept
// until the queue takes them all, so a list that no longer starts as it did
// holds only new ones.
func appended(before, after []int) int {
	if len(after) >= len(before) && slices.Equal(after[:len(before)], before) {
		return len(after) - len(before)
	}
	return len(after)
}

// The cell a pillar search gives up on counts against its tick like any other,
// though the search ends ticks after the cell was picked.
func TestBuildCountsTheCellAPillarSearchSetsAside(t *testing.T) {
	w := flatWorld(60)
	w.fill("air", 0, 7, 0, 59, 16, 59)
	w.fill("stone", 13, 1, 13, 27, 3, 27)
	w.fill("air", 14, 1, 14, 26, 3, 26)
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(2, 1, 20))
	r.chest[0] = slotStack{idOakPlanks, 25, 501}
	r.chest[1] = slotStack{idNetherrack, 64, 502}
	cells := []BuildCell{{Pos: protocol.BlockPos{20, 1, 20}, Block: "stone"}}
	w[cells[0].Pos] = "stone"
	for x := int32(18); x < 23; x++ {
		for z := int32(18); z < 23; z++ {
			cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 6, z}, Block: "oak_planks"})
		}
	}
	chest := chestPos
	b := NewBuild(w, r.self, BuildSpec{Cells: cells, Materials: &chest}, WithScaffold(record(t)))
	most, searched := 0, false
	for range 20000 {
		before := slices.Clone(b.deferred)
		st, _ := b.Step(context.Background(), r)
		searched = searched || b.stage == bsPillarPlan
		most = max(most, appended(before, b.deferred))
		if st != Running {
			break
		}
	}
	if !searched || most != 4 {
		t.Errorf("searched %v; set aside %d cells in one tick, want 4", searched, most)
	}
}

// A candidate rejected from one cell is tried again from another, whether or
// not a search of it was under way when the unit moved.
func TestAPillarSearchStartsAgainWhenTheUnitMovesBetweenCandidates(t *testing.T) {
	w, found := outOfWalking()
	// The first base can be walked to from outside the box, and not from in it.
	found = found[:2]
	found[0] = pillarChoice{base: protocol.BlockPos{5, 1, 1}, height: 2, cells: []int{0, 1}}
	w.fill("stone", 0, 1, 0, 3, 3, 3)
	w.fill("air", 1, 1, 1, 2, 3, 2)
	s := newPillarSearch(found, nil)
	at, moved := feetAt(1, 1, 1), false
	for range 2000 {
		best, ok, over := s.step(w, act.Pose{Feet: at, OnGround: true}, nil)
		if over {
			if !ok || best.base != found[0].base {
				t.Fatalf("moved %v: ok %v, base %v", moved, ok, best.base)
			}
			return
		}
		// Between two searches: the first has failed, the next not begun.
		if !moved && s.planner == nil {
			at, moved = feetAt(1, 1, 5), true
		}
	}
	t.Fatal("never over")
}

// Back where a walk failed, it is searched again: the unit has been elsewhere
// since, and others may have been about.
func TestBuildForgetsDeadWalksWhenTheUnitIsElsewhere(t *testing.T) {
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{11, 1, 11}, Block: "oak_planks"}}})
	from, to := protocol.BlockPos{8, 1, 8}, protocol.BlockPos{5, 6, 5}
	b.dead.remember(from, to, path.ErrNoPath)
	if _, err := b.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err := b.dead.lookup(from, to); err != nil {
		t.Errorf("still remembered: %v", err)
	}
}

// A search sliced over many ticks is planning on each of them, or the slow log
// would start its clock over at every one.
func TestEverySliceOfAWalkCountsAsPlanning(t *testing.T) {
	w, found := outOfWalking()
	r := creativeRig(t, w, 1, 1, 1)
	var d deadWalks
	n := newNavigator(w, found[0].base, arriveSlack)
	n.dead = &d
	for i := range 4 {
		d.planned = false
		if st, err := n.step(r); st != Running {
			t.Fatalf("slice %d: %v, %v", i, st, err)
		}
		if !d.planned {
			t.Errorf("slice %d was not counted", i)
		}
	}
}
