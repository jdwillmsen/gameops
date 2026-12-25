package skill

import (
	"errors"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// lowOak is the small vanilla oak: a trunk of four whose lowest leaves are at
// the head height of a unit on the ground.
func lowOak() simWorld {
	w := flatWorld(18)
	w.fill("air", 0, 7, 0, 17, 8, 17)
	w.fill("oak_leaves", treeX-2, 2, treeZ-2, treeX+2, 3, treeZ+2)
	w.fill("oak_leaves", treeX-1, 4, treeZ-1, treeX+1, 5, treeZ+1)
	w.fill("oak_log", treeX, 1, treeZ, treeX, 4, treeZ)
	return w
}

func leafArea() Area {
	return Area{Min: protocol.BlockPos{3, 1, 3}, Max: protocol.BlockPos{13, 7, 13}}
}

func TestFellReachesADropUnderHeadHeightLeaves(t *testing.T) {
	w := lowOak()
	r := fellRig(t, w, 32)
	st, err := r.run(newFell(w, r, 3, InArea(leafArea())), 6000)
	if st != Done || err != nil {
		t.Fatalf("got %v, %v with %d oak_log held; want done", st, err, r.have("oak_log"))
	}
}

func TestMineLeavesLeavesAloneUnlessItIsALog(t *testing.T) {
	w := lowOak()
	w.fill("gravel", treeX, 1, treeZ, treeX, 1, treeZ)
	w.fill("air", treeX, 2, treeZ, treeX, 4, treeZ)
	leaves := w.count("oak_leaves")
	r := fellRig(t, w, 0)
	s := NewMineBlockWith(w, r.self, "gravel", "gravel", "", 1, 0, InArea(leafArea()))
	if st, _ := r.run(s, 6000); st != Failed {
		t.Fatalf("got %v, want the drop to stay out of reach", st)
	}
	if got := w.count("oak_leaves"); got != leaves {
		t.Errorf("broke %d leaves to reach gravel", leaves-got)
	}
}

func TestMineDoesNotBreakLeavesOutsideItsArea(t *testing.T) {
	w := lowOak()
	area := Area{Min: protocol.BlockPos{treeX, 1, treeZ}, Max: protocol.BlockPos{treeX, 7, treeZ}}
	leaves := w.count("oak_leaves")
	r := fellRig(t, w, 0)
	s := NewMineBlockWith(w, r.self, "oak_log", "oak_log", "axe", 1, 0, InArea(area))
	if st, _ := r.run(s, 6000); st != Failed {
		t.Fatalf("got %v, want the drop to stay out of reach", st)
	}
	if got := w.count("oak_leaves"); got != leaves {
		t.Errorf("broke %d leaves outside the area", leaves-got)
	}
}

func TestMineStopWhileClearingLeavesAbortsTheBreak(t *testing.T) {
	w := lowOak()
	r := fellRig(t, w, 0)
	s := NewMineBlockWith(w, r.self, "oak_log", "oak_log", "axe", 1, 0, InArea(leafArea())).(*Mine)
	for i := 0; i < 2000 && (s.leaves == nil || !s.leaves.brk.open); i++ {
		if st, err := s.Step(t.Context(), r); st != Running {
			t.Fatalf("ended %v, %v before clearing any leaf", st, err)
		}
	}
	if s.leaves == nil || !s.leaves.brk.open {
		t.Fatal("never started on a leaf")
	}
	s.Stop(r)
	if r.aborts != 1 || r.breaking != nil {
		t.Errorf("aborts = %d, breaking = %v; want the leaf break aborted", r.aborts, r.breaking)
	}
}

// stepDown is a unit on a block, one diagonal step above the cell it is bound
// for, with leaves in the cells given.
func stepDown(leaves ...protocol.BlockPos) (simWorld, *leafWay, act.Pose) {
	w := flatWorld(10)
	w[protocol.BlockPos{3, 1, 3}] = "dirt"
	for _, l := range leaves {
		w[l] = "oak_leaves"
	}
	return w, &leafWay{to: protocol.BlockPos{4, 1, 4}}, act.Pose{Feet: feetAt(3, 2, 3), OnGround: true}
}

func wayLeaves(t *testing.T, w simWorld, way *leafWay, area *Area, p act.Pose) []protocol.BlockPos {
	t.Helper()
	_, leaves, err := way.next(w, area, p)
	if err != nil {
		t.Fatal(err)
	}
	return leaves
}

func TestLeafWayLeavesTheSidesUnderItsFeetAlone(t *testing.T) {
	sides := []protocol.BlockPos{{4, 1, 3}, {3, 1, 4}}
	for name, area := range map[string]*Area{
		"no area":      nil,
		"outside area": {Min: protocol.BlockPos{5, 0, 5}, Max: protocol.BlockPos{9, 6, 9}},
	} {
		w, way, p := stepDown(sides...)
		if got := wayLeaves(t, w, way, area, p); len(got) != 0 {
			t.Errorf("%s: would break %v under its feet", name, got)
		}
	}
}

func TestLeafWaySeesHeadHeightLeavesOnAStepDown(t *testing.T) {
	head := protocol.BlockPos{4, 3, 4}
	w, way, p := stepDown(head)
	if got := wayLeaves(t, w, way, nil, p); !slices.Contains(got, head) {
		t.Errorf("way through %v, want the leaf at head height %v", got, head)
	}
	area := &Area{Min: protocol.BlockPos{0, 0, 0}, Max: protocol.BlockPos{9, 2, 9}}
	if got := wayLeaves(t, w, way, area, p); len(got) != 0 {
		t.Errorf("would break %v above the area", got)
	}
}

func TestLeafWayGivesUpAfterTooManyLeaves(t *testing.T) {
	w := lowOak()
	r := fellRig(t, w, 0)
	way := &leafWay{to: protocol.BlockPos{treeX - 1, 1, treeZ}, taken: maxLeafBreaks}
	s := NewMineBlockWith(w, r.self, "oak_log", "oak_log", "axe", 1, 0).(*Mine)
	var err error
	for i := 0; i < 600 && err == nil; i++ {
		var done bool
		if done, err = way.step(s, r, r.Pose()); done {
			t.Fatal("the way opened past the limit")
		}
	}
	if !errors.Is(err, errLeafWayShut) {
		t.Errorf("err = %v, want the way given up", err)
	}
}

// A unit on a slab stands above the floor of its own cell, so the column it
// leaves reaches cells a task area beginning past it does not cover.
func TestLeafWayCollectsNoLeavesOutsideTheArea(t *testing.T) {
	w := flatWorld(10)
	w[protocol.BlockPos{1, 1, 1}] = "oak_slab"
	w[protocol.BlockPos{0, 1, 1}] = "oak_leaves"
	way := &leafWay{to: protocol.BlockPos{0, 1, 2}}
	area := &Area{Min: protocol.BlockPos{0, 0, 2}, Max: protocol.BlockPos{9, 6, 9}}
	p := act.Pose{Feet: feetAt(1, 1.5, 1), OnGround: true}
	if got := wayLeaves(t, w, way, area, p); len(got) != 0 {
		t.Errorf("would break %v outside the area", got)
	}
}
