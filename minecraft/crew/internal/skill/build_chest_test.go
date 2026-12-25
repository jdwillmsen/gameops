package skill

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// survivalBuild is a unit outside creative mode beside a stocked chest, with
// a wall of planks and glass to stamp.
func survivalBuild(t *testing.T, planks, glass int) (*rig, simWorld, *Build) {
	t.Helper()
	w := flatWorld(14)
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(1, 1, 1))
	r.chest[0] = slotStack{idOakPlanks, planks, 501}
	r.chest[1] = slotStack{idGlass, glass, 502}
	var cells []BuildCell
	for x := int32(8); x < 12; x++ {
		cells = append(cells,
			BuildCell{Pos: protocol.BlockPos{x, 1, 9}, Block: "oak_planks"},
			BuildCell{Pos: protocol.BlockPos{x, 2, 9}, Block: "glass"})
	}
	chest := chestPos
	return r, w, NewBuild(w, r.self, BuildSpec{Cells: cells, Materials: &chest})
}

func TestBuildFetchesItsBlocksFromTheMaterialsChest(t *testing.T) {
	r, w, b := survivalBuild(t, 10, 10)
	if err := b.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w.count("oak_planks") != 4 || w.count("glass") != 4 {
		t.Errorf("%d planks, %d glass, want 4 of each", w.count("oak_planks"), w.count("glass"))
	}
	// Only what the stamp needs leaves the chest.
	if r.chest[0].count != 6 || r.chest[1].count != 6 {
		t.Errorf("chest left with %d planks and %d glass, want 6 of each", r.chest[0].count, r.chest[1].count)
	}
	if rep := b.Report(); rep.Placed != 8 {
		t.Errorf("report %+v", rep)
	}
}

func TestBuildGoesBackToTheChestWhenItRunsOut(t *testing.T) {
	r, w, b := survivalBuild(t, 2, 10)
	// Restocked only once the first load is being placed, as by a hauler.
	r.onPlaced = func(*protocol.UseItemTransactionData, protocol.BlockPos, float32) {
		if r.placed == 1 {
			r.chest[2] = slotStack{idOakPlanks, 8, 503}
		}
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w.count("oak_planks") != 4 || r.opens < 2 {
		t.Errorf("%d planks after %d chest visits", w.count("oak_planks"), r.opens)
	}
}

func TestBuildFailsNamingABlockTheChestLacks(t *testing.T) {
	r, _, b := survivalBuild(t, 10, 0)
	r.chest[1] = slotStack{}
	st, err := r.run(b, 4000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "the materials chest has no glass") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestBuildPlacesMoreKindsThanTheHotbarHasRoomFor(t *testing.T) {
	t.Parallel()
	r, w, b := survivalBuild(t, 10, 10)
	for slot := 0; slot < 8; slot++ {
		r.give(slot, idDirt, 1)
	}
	if st, err := r.run(b, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w.count("oak_planks") != 4 || w.count("glass") != 4 {
		t.Errorf("%d planks, %d glass, want 4 of each", w.count("oak_planks"), w.count("glass"))
	}
}

func TestBuildRefusesMoreKindsThanAFullInventoryCanTake(t *testing.T) {
	r, _, b := survivalBuild(t, 10, 10)
	for slot := 0; slot < inventorySlots-1; slot++ {
		r.give(slot, idDirt, 1)
	}
	st, err := r.run(b, 100)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "2 kinds of block and the inventory has room for 1") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placeClicks != 0 || r.opens != 0 {
		t.Errorf("clicked %d times and opened the chest %d times", r.placeClicks, r.opens)
	}
}

func TestBuildTakesTheItemThatPlacesTheBlockFromTheChest(t *testing.T) {
	w := flatWorld(14)
	w[chestPos] = "chest"
	r := newRig(t, w, feetAt(1, 1, 1))
	r.chest[0] = slotStack{idComparator, 3, 501}
	at := protocol.BlockPos{8, 1, 9}
	chest := chestPos
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "unpowered_comparator"}}, Materials: &chest})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[at] != "unpowered_comparator" || b.Report().Placed != 1 || r.chest[0].count != 2 {
		t.Errorf("block %q, report %+v, %d left in the chest", w[at], b.Report(), r.chest[0].count)
	}
}
