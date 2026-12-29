package skill

import (
	"errors"
	"testing"
)

// gatherChain is the gather_and_deposit task's mine and deposit.
func gatherChain(r *rig, w simWorld, qty int) []Skill {
	mine := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", qty, 0)
	return []Skill{
		NewUnload(w, r.self, chestPos, "cobblestone", qty, mine),
		NewStore(w, r.self, chestPos, "cobblestone", qty),
	}
}

func runChain(t *testing.T, r *rig, chain []Skill) error {
	t.Helper()
	for _, sk := range chain {
		if err := sk.Ready(r.self()); err != nil {
			return err
		}
		if st, err := r.run(sk, 6000); st != Done {
			if err == nil {
				t.Fatalf("%s: status %v", sk.Name(), st)
			}
			return err
		}
	}
	return nil
}

func gatherRig(t *testing.T) (*rig, simWorld) {
	w := quarry()
	w[chestPos] = "chest"
	return withPickaxe(newRig(t, w, feetAt(2, 1, 2))), w
}

// fillBag puts full stacks of an item in slots from to to.
func fillBag(r *rig, item int32, from, to int) {
	for slot := from; slot < to; slot++ {
		r.give(slot, item, 64)
	}
}

func TestAUnitFullOfItsTargetPutsItAwayThenGathers(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	fillBag(r, idCobblestone, 1, 25)
	fillBag(r, idDirt, 25, 36)
	if err := runChain(t, r, gatherChain(r, w, 16)); err != nil {
		t.Fatal(err)
	}
	// The reserve of 64 stays; the rest of the old stock and what was
	// gathered are in the chest.
	if got := r.have("cobblestone"); got != 64 {
		t.Errorf("cobblestone kept = %d, want 64", got)
	}
	if got := r.stored(chestPos, idCobblestone); got != 24*64-64+16 {
		t.Errorf("chest = %d, want %d", got, 24*64-64+16)
	}
	if got := r.have("dirt"); got != 11*64 {
		t.Errorf("dirt = %d, want it untouched", got)
	}
}

func TestLeftoversGoInWithTheNormalDeposit(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	fillBag(r, idCobblestone, 1, 4)
	if err := runChain(t, r, gatherChain(r, w, 8)); err != nil {
		t.Fatal(err)
	}
	if got := r.have("cobblestone"); got != 64 {
		t.Errorf("cobblestone kept = %d, want the reserve of 64", got)
	}
	if got := r.stored(chestPos, idCobblestone); got != 3*64+8-64 {
		t.Errorf("chest = %d", got)
	}
}

func TestAStockUnderTheReserveIsLeftAlone(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	r.give(1, idCobblestone, 40)
	if err := runChain(t, r, gatherChain(r, w, 8)); err != nil {
		t.Fatal(err)
	}
	if r.have("cobblestone") != 40 || r.stored(chestPos, idCobblestone) != 8 {
		t.Errorf("kept %d, stored %d, want 40 and 8", r.have("cobblestone"), r.stored(chestPos, idCobblestone))
	}
}

func TestABagFullOfOtherThingsIsReportedWithoutBreaking(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	fillBag(r, idDirt, 1, 36)
	err := runChain(t, r, gatherChain(r, w, 8))
	if !errors.Is(err, ErrInventoryFull) {
		t.Fatalf("err %v, want a full inventory", err)
	}
	if r.breaks != 0 {
		t.Errorf("broke %d blocks it could not carry", r.breaks)
	}
}

func TestABagThatFillsWhileGatheringIsNotAMissedPickup(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	fillBag(r, idDirt, 1, 35)
	r.give(35, idCobblestone, 62)
	err := runChain(t, r, gatherChain(r, w, 8))
	if !errors.Is(err, ErrInventoryFull) {
		t.Fatalf("err %v, want a full inventory", err)
	}
	if r.breaks != 2 {
		t.Errorf("breaks = %d, want the two there was room for", r.breaks)
	}
}

func TestAFullChestIsReportedForAFullBag(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	for i := range r.chest {
		r.chest[i] = slotStack{idDirt, 64, int32(900 + i)}
	}
	fillBag(r, idCobblestone, 1, 36)
	err := runChain(t, r, gatherChain(r, w, 8))
	if !errors.Is(err, ErrChestFull) {
		t.Fatalf("err %v, want a full chest", err)
	}
	if r.breaks != 0 || r.have("cobblestone") != 35*64 {
		t.Errorf("breaks %d, cobblestone %d", r.breaks, r.have("cobblestone"))
	}
}
