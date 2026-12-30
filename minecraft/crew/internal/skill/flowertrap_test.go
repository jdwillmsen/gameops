package skill

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A flower has no collision, so a unit standing in one is not walled in by it.
func TestNavigateOutOfAFlowerTakesNoClimb(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"open_eyeblossom", "closed_eyeblossom", "torchflower", "wildflowers", "golden_dandelion"} {
		w := flatWorld(20)
		w[headChest] = "chest"
		w[protocol.BlockPos{4, 1, 4}] = name
		r := newRig(t, w, feetAt(4, 1, 4))
		r.give(1, idCobblestone, 16)

		st, err := r.run(NewNavigate(w, r.self, protocol.BlockPos{9, 1, 4}, 0.75), 4000)

		if st != Done || err != nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
		if r.jumps != 0 || w[protocol.BlockPos{4, 1, 4}] != name {
			t.Errorf("%s: %d jumps, the cell holds %q", name, r.jumps, w[protocol.BlockPos{4, 1, 4}])
		}
	}
}

// The server places nothing into a flower, so a trapped unit standing in one
// has to pillar from beside it.
func TestShaftTrappedInAFlowerClimbsFromBesideIt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"closed_eyeblossom", "poppy", "oak_sapling"} {
		w, r, s := pitShaft(t, emptyJournal(t))
		w.fill("air", 21, -2, 20, 21, 0, 20)
		flower := protocol.BlockPos{20, -2, 20}
		w[flower] = name

		if st, err := r.run(s, 8000); st != Done || err != nil {
			t.Fatalf("%s: status %v, err %v", name, st, err)
		}
		if w[flower] != name {
			t.Errorf("%s: the cell now holds %q", name, w[flower])
		}
	}
}

func TestShaftTrappedInAFlowerWithNoCellBesideItSaysSo(t *testing.T) {
	t.Parallel()
	w, r, s := pitShaft(t, emptyJournal(t))
	flower := protocol.BlockPos{20, -2, 20}
	w[flower] = "poppy"

	st, err := r.run(s, 8000)

	if st != Failed || err == nil || !strings.Contains(err.Error(), "poppy") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[flower] != "poppy" || r.breaks != 0 || r.jumps != 0 {
		t.Errorf("cell %q, %d breaks, %d jumps", w[flower], r.breaks, r.jumps)
	}
}

// A pillar cannot start in a flower's cell, so felling has to build from
// another side of the trunk.
func TestFellPillarsFromASideWithNoFlower(t *testing.T) {
	t.Parallel()
	w := oak(7)
	clear := protocol.BlockPos{treeX + 1, 1, treeZ + 1}
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if c := (protocol.BlockPos{treeX + dx, 1, treeZ + dz}); (dx != 0 || dz != 0) && c != clear {
				w[c] = "cornflower"
			}
		}
	}
	r := fellRig(t, w, 3)

	st, err := r.run(newFell(w, r, 7), 6000)

	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %d logs", st, err, r.have("oak_log"))
	}
	if n := w.count("cornflower"); n != 7 {
		t.Errorf("%d cornflowers left, want 7", n)
	}
}

// A grove that took nothing because every placement failed is a failed task,
// so a flower must not count as a cell to try.
func TestPlantOnAGroveFullOfFlowersIsDone(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"poppy", "open_eyeblossom"} {
		w := flatWorld(14)
		w.fill("grass_block", 0, 0, 0, 13, 0, 13)
		for _, x := range []int32{0, 4, 8} {
			for _, z := range []int32{0, 4, 8} {
				w[protocol.BlockPos{x, 1, z}] = name
			}
		}
		r := newRig(t, w, feetAt(1, 1, 2))
		r.give(0, idSapling, 20)

		st, err := r.run(NewPlant(w, r.self, "oak_sapling", groveArea(), 4, 20), 6000)

		if st != Done || err != nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
	}
}

func TestReplantDoesNotCountAFlowerCellAsPlantable(t *testing.T) {
	t.Parallel()
	w := flatWorld(8)
	w.fill("grass_block", 0, 0, 0, 7, 0, 7)
	cell := protocol.BlockPos{3, 1, 3}
	r := &Replant{world: w}
	if !r.plantable(cell) {
		t.Fatal("open grass is not plantable")
	}
	for _, name := range []string{"poppy", "open_eyeblossom", "oak_sapling"} {
		w[cell] = name
		if r.plantable(cell) {
			t.Errorf("%s reads as plantable", name)
		}
	}
}

func TestShaftPutsNoTorchInAFlower(t *testing.T) {
	t.Parallel()
	w := flatWorld(8)
	at := protocol.BlockPos{2, 1, 2}
	m := &MineShaft{world: w, torchFrom: at, at: protocol.BlockPos{3, 1, 2}}
	if _, ok := m.torchCell(); !ok {
		t.Fatal("no torch cell on open ground")
	}
	w[at] = "poppy"
	if c, ok := m.torchCell(); ok {
		t.Errorf("torch cell %v holds a poppy", c)
	}
}

func TestShaftAnchorsABridgeClearOfAFlower(t *testing.T) {
	t.Parallel()
	w := simWorld{}
	w.fill("air", 0, 0, 0, 8, 4, 8)
	floor := protocol.BlockPos{4, 1, 4}
	behind, below := protocol.BlockPos{3, 1, 4}, protocol.BlockPos{4, 0, 4}
	// Either place would hold the floor, the one behind being tried first.
	w[protocol.BlockPos{3, 2, 4}], w[protocol.BlockPos{5, 0, 4}] = "stone", "stone"
	w[behind] = "poppy"
	r := newRig(t, w, feetAt(2, 1, 4))
	r.give(0, idCobblestone, 8)
	m := &MineShaft{world: w, self: r.self, bridgeAt: floor, spec: ShaftSpec{Dir: [2]int32{1, 0}}}

	if !m.anchor() {
		t.Fatal("no anchor")
	}
	if got := m.sub.(*Place).target; got != below {
		t.Errorf("anchor at %v, want %v", got, below)
	}
}
