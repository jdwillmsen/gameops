package skill

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// haulSource is a second chest, so a haul's source and destination differ.
var haulSource = protocol.BlockPos{8, 1, 8}

// leftoverHaulRig holds three stacks left over by earlier hauls, with one more stack
// waiting in the source.
func leftoverHaulRig(t *testing.T) (*rig, simWorld, *Haul) {
	r, w := gatherRig(t)
	w[haulSource] = "chest"
	r.chestFor(haulSource)[0] = slotStack{idCobblestone, 64, 800}
	fillBag(r, idCobblestone, 1, 4)
	h := NewHaul(w, r.self, []protocol.BlockPos{haulSource}, chestPos, map[string]int{"cobblestone": 64})
	return r, w, h.(*Haul)
}

func TestAHaulMovesWhatWasAskedAndTheLeftoversBesides(t *testing.T) {
	t.Parallel()
	r, _, h := leftoverHaulRig(t)
	if st, err := r.run(h, 2400); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.stored(haulSource, idCobblestone); got != 0 {
		t.Errorf("left in the source = %d, want none", got)
	}
	// 64 asked for, and the 128 held beyond the reserve.
	if got := r.stored(chestPos, idCobblestone); got != 64+128 {
		t.Errorf("destination = %d, want 192", got)
	}
	if h.Progress() != 64 || r.have("cobblestone") != 64 {
		t.Errorf("progress %d, kept %d, want 64 and 64", h.Progress(), r.have("cobblestone"))
	}
}

func TestAHaulClearsABagOfLeftoversToTakeItsCargo(t *testing.T) {
	t.Parallel()
	r, _, h := leftoverHaulRig(t)
	fillBag(r, idCobblestone, 4, 21)
	fillBag(r, idDirt, 21, 36)
	fillBag(r, idDirt, 0, 1)
	if st, err := r.run(h, 6000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.stored(haulSource, idCobblestone) != 0 || r.stored(chestPos, idCobblestone) != 20*64 || h.Progress() != 64 {
		t.Errorf("source %d, destination %d, progress %d", r.stored(haulSource, idCobblestone), r.stored(chestPos, idCobblestone), h.Progress())
	}
}

func TestAHaulThatDeliveredItsQuotaSucceedsThoughLeftoversDoNotFit(t *testing.T) {
	t.Parallel()
	r, _, h := leftoverHaulRig(t)
	for i := 1; i < len(r.chest); i++ {
		r.chest[i] = slotStack{idDirt, 64, int32(900 + i)}
	}
	if st, err := r.run(h, 2400); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if h.Progress() != 64 || r.stored(haulSource, idCobblestone) != 0 || r.have("cobblestone") != 3*64 {
		t.Errorf("progress %d, source %d, carried %d", h.Progress(), r.stored(haulSource, idCobblestone), r.have("cobblestone"))
	}
}

func TestAHaulIntoAFullBagSaysSo(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	r.chest[0] = slotStack{idCobblestone, 64, 900}
	fillBag(r, idDirt, 0, 36)
	h := NewHaul(w, r.self, []protocol.BlockPos{chestPos}, chestPos, map[string]int{"cobblestone": 64})
	_, err := r.run(h, 1200)
	if !errors.Is(err, ErrInventoryFull) {
		t.Fatalf("err %v, want a full inventory", err)
	}
}

func TestAShaftKeepsOnlyTheReserveOfOldRubble(t *testing.T) {
	m := &MineShaft{base: map[string]int{"dirt": 640, "cobblestone": 3, "raw_iron": 9}, pol: policyOf(nil)}
	for name, want := range map[string]int{"dirt": 64, "cobblestone": bridgeReserve, "raw_iron": 9} {
		if got := m.keep(name); got != want {
			t.Errorf("keep %s = %d, want %d", name, got, want)
		}
	}
}

func TestADepositThatFillsTheChestAfterTheQuotaSucceeds(t *testing.T) {
	t.Parallel()
	r, w := gatherRig(t)
	for i := 1; i < len(r.chest); i++ {
		r.chest[i] = slotStack{idDirt, 64, int32(900 + i)}
	}
	r.chest[0] = slotStack{idCobblestone, 48, 900}
	fillBag(r, idCobblestone, 1, 4)
	store := NewStore(w, r.self, chestPos, "cobblestone", 16)
	if err := store.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := r.run(store, 1200); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.stored(chestPos, idCobblestone); got != 64 {
		t.Errorf("chest = %d, want the 16 that fitted", got)
	}
}

func TestADiveStoresTheRubbleAnEarlierOneLeft(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	r := shaftRig(t, w)
	fillBag(r, idDirt, 20, 23)
	if st, err := r.run(newShaft(t, w, r, shaftSpec(4, 0, 0), nil), 12000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := chestCount(r, idDirt); got != 3*64-64 || r.have("dirt") != 64 {
		t.Errorf("chest %d, kept %d, want 128 and 64", got, r.have("dirt"))
	}
}

// herdStoreRig culls one cow of a unit that already carries count of an item,
// and stores the takings.
func herdStoreRig(t *testing.T, item int32, count int) *rig {
	t.Helper()
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	r.world[chestPos] = "chest"
	// One oversized stack: the herd adds its beef by rewriting slot 5.
	slot := 6
	if item == idBeef {
		slot = 5
	}
	r.give(slot, item, count)
	tend, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if st, err := r.run(NewHerdStore(r.world, r.self, chestPos, tend), 1200); st != Done || err != nil {
		t.Fatalf("store: status %v, err %v", st, err)
	}
	return r
}

func TestHerdStoreTakesMeatHeldBeyondTheReserve(t *testing.T) {
	t.Parallel()
	r := herdStoreRig(t, idBeef, 200)
	if r.have("beef") != 128 || r.stored(chestPos, idBeef) != 202-128 {
		t.Errorf("kept %d, stored %d", r.have("beef"), r.stored(chestPos, idBeef))
	}
}

func TestHerdStoreKeepsCookedMeat(t *testing.T) {
	t.Parallel()
	r := herdStoreRig(t, int32(341), 192)
	if r.have("cooked_beef") != 192 || r.stored(chestPos, int32(341)) != 0 {
		t.Errorf("kept %d, stored %d", r.have("cooked_beef"), r.stored(chestPos, int32(341)))
	}
}
