package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func returnFails(t *testing.T, r *rig, s Skill, want string) {
	t.Helper()
	st, err := r.run(s, 5000)
	if st != Failed || err == nil || !strings.HasPrefix(err.Error(), "return incomplete") || !strings.Contains(err.Error(), want) {
		t.Fatalf("status %v, err %v, want %q; carried %v", st, err, want, r.carried())
	}
}

// A kit pack that replaces what the unit no longer carries must not have it
// fill the chests for ever.
func TestReturnStopsWhenTheServerHandsItemsBack(t *testing.T) {
	for name, c := range map[string]struct {
		item  int32
		count int
	}{"tool": {idWoodenPick, 1}, "stack": {idCobblestone, 64}} {
		t.Run(name, func(t *testing.T) {
			r, w := returnRig(t)
			r.give(0, c.item, c.count)
			r.give(1, idDirt, 1)
			r.onTick = func() {
				if r.inv[0].count == 0 {
					r.give(0, c.item, c.count)
				}
			}
			returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos, secondChest}), "came back")
			if got := stored(r.chestFor(chestPos), r.chestFor(secondChest))[c.item]; got > 2*c.count {
				t.Errorf("the chests took %d, more than two rounds", got)
			}
		})
	}
}

func TestReturnStopsWhenTheServerPutsArmourBackOn(t *testing.T) {
	r, w := returnRig(t)
	r.wearBody(0, idIronHelmet)
	since := 0
	r.onTick = func() {
		if r.worn[0].count != 0 {
			return
		}
		if since++; since > 5 {
			r.wearBody(0, idIronHelmet)
		}
	}
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "came back")
	if got := stored(r.chestFor(chestPos))[idIronHelmet]; got > 1 {
		t.Errorf("the chest took %d helmets", got)
	}
}

func TestReturnGivesAKitPackTimeToStandDown(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idCobblestone, 5)
	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
	for range returnLead {
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}
	if r.requests != 0 {
		t.Errorf("%d item requests before the wait was over", r.requests)
	}
}

func TestReturnIsNotDoneUntilTheServerSendsTheInventoryAgain(t *testing.T) {
	r, w := returnRig(t)
	r.resends = false
	r.give(0, idCobblestone, 5)
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "did not send the inventory again")
}

func TestReturnWaitsForTheFirstInventory(t *testing.T) {
	w := chestWorld()
	r := newRig(t, w, feetAt(6, 1, 5))
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "has not sent the inventory")
}

func TestReturnPutsWeaponsInLast(t *testing.T) {
	r, w := returnRig(t)
	chest := r.chestFor(chestPos)
	for i := range chest[:26] {
		chest[i] = slotStack{idGravel, 64, int32(800 + i)}
	}
	r.give(0, idIronSword, 1)
	r.give(1, idOakLog, 1)
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "chest is full")
	if r.have("iron_sword") != 1 || r.have("oak_log") != 0 {
		t.Errorf("carried %v, want the sword kept for last", r.carried())
	}
}

func TestReturnTriesAnotherSlotWhenAMergeIsRefused(t *testing.T) {
	r, w := returnRig(t)
	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}).(*ReturnInventory)
	if !s.atChest("cobblestone", 1).(*Deposit).skipRefused {
		t.Error("a refused merge would strand the item")
	}
}

func TestReturnPassesOverAChestItCannotOpen(t *testing.T) {
	r, w := returnRig(t)
	w[chestPos] = "stone"
	r.give(0, idCobblestone, 5)
	r.give(1, idDirt, 5)
	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos, secondChest}), 5000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := stored(r.chestFor(secondChest)); got[idCobblestone] != 5 || got[idDirt] != 5 {
		t.Errorf("stored %v", got)
	}
}

func TestReturnSkipsOnlyTheItemTheServerCannotName(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, 999, 1)
	r.give(1, idDirt, 5)
	r.give(2, idOakLog, 5)
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "item table")
	if got := stored(r.chestFor(chestPos)); got[idDirt] != 5 || got[idOakLog] != 5 {
		t.Errorf("stored %v, carried %v", got, r.carried())
	}
}

func TestReturnShutsItsWindowAndCarriesOnAfterAnInterruption(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idCobblestone, 64)
	r.give(1, idDirt, 5)
	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
	for i := 0; r.requests == 0; i++ {
		if st, err := s.Step(context.Background(), r); st != Running || i > 1000 {
			t.Fatalf("status %v, err %v before the first stack moved", st, err)
		}
	}
	s.(Stopper).Stop(r)
	if open, _, _ := r.Container(); open {
		t.Fatal("stop left the chest open")
	}
	s.(Resumer).Resume()
	st, err := r.run(s, 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, carried %v", st, err, r.carried())
	}
	if got := stored(r.chestFor(chestPos)); got[idCobblestone] != 64 || got[idDirt] != 5 {
		t.Errorf("stored %v", got)
	}
}

func TestReturnKeepsAPieceThatNeverComesOff(t *testing.T) {
	r, w := returnRig(t)
	r.wearBody(0, idIronHelmet)
	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
	r.onTick = func() {
		if r.worn[0].count == 0 {
			r.wearBody(0, idIronHelmet)
		}
	}
	returnFails(t, r, s, "did not show a piece taken off")
}

func TestReturnDoesNotTakeArmourOffWithNowhereToPutIt(t *testing.T) {
	r, w := returnRig(t)
	chest := r.chestFor(chestPos)
	for i := range chest {
		chest[i] = slotStack{idGravel, 64, int32(800 + i)}
	}
	for i := range mainSlots {
		r.give(i, idDirt, 64)
	}
	r.wearBody(0, idIronHelmet)
	returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "no free slot")
	if r.requests != 0 {
		t.Errorf("sent %d item requests", r.requests)
	}
}

func TestReturnFollowsAPieceThatIsRenumberedComingOff(t *testing.T) {
	r, w := returnRig(t)
	r.renumberUnworn = true
	r.wearBody(0, idIronHelmet)
	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, carried %v", st, err, r.carried())
	}
	if got := stored(r.chestFor(chestPos))[idIronHelmet]; got != 1 {
		t.Errorf("stored %d helmets", got)
	}
}

// gridRig has a stack left in its crafting grid, which the inventory does not
// list.
type gridRig struct {
	*rig
	held, stuck bool
}

func (g *gridRig) GridHeld() (bool, bool) { return g.held, false }

func (g *gridRig) EmptyGrid() {
	if !g.stuck {
		g.held = false
		g.give(2, idCobblestone, 3)
	}
}

func TestReturnEmptiesTheCraftingGrid(t *testing.T) {
	for _, stuck := range []bool{false, true} {
		r, w := returnRig(t)
		g := &gridRig{rig: r, held: true, stuck: stuck}
		r.give(0, idCobblestone, 5)
		s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
		st, err := Running, error(nil)
		for i := 0; i < 3000 && st == Running; i++ {
			st, err = s.Step(context.Background(), g)
		}
		if stuck {
			if st != Failed || err == nil || !strings.Contains(err.Error(), "crafting grid") {
				t.Errorf("stuck grid: status %v, err %v", st, err)
			}
			continue
		}
		if st != Done || err != nil {
			t.Fatalf("status %v, err %v, carried %v", st, err, r.carried())
		}
		if got := stored(r.chestFor(chestPos))[idCobblestone]; got != 8 {
			t.Errorf("stored %d cobblestone, want 8", got)
		}
	}
}
