package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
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
