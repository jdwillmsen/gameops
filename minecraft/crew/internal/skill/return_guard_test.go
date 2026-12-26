package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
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

func TestReturnPutsAwayWhatItPicksUpAfterPuttingTheSameAway(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idCobblestone, 64)
	r.give(1, idDirt, 1)
	picked := false
	r.onTick = func() {
		if !picked && r.inv[0].count == 0 {
			picked = true
			r.give(0, idCobblestone, 1)
		}
	}
	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 5000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, carried %v", st, err, r.carried())
	}
	if got := stored(r.chestFor(chestPos))[idCobblestone]; !picked || got != 65 {
		t.Errorf("picked %v, stored %d cobblestone, want 65", picked, got)
	}
}

// A different piece in an emptied body slot is the server's doing too.
func TestReturnStopsWhenAnEmptiedBodySlotIsFilled(t *testing.T) {
	for name, slot := range map[string]int{"armour": 0, "offhand": 4} {
		t.Run(name, func(t *testing.T) {
			r, w := returnRig(t)
			r.wearBody(slot, idIronHelmet)
			since, filled := 0, false
			r.onTick = func() {
				if filled || r.worn[slot].count != 0 {
					return
				}
				if since++; since > 5 {
					filled = true
					r.wearBody(slot, idIronBoots)
				}
			}
			returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "came back")
		})
	}
}

func TestReturnNeedsArmourAndOffhandSentAgain(t *testing.T) {
	for name, window := range map[string]uint32{"armour": protocol.WindowIDArmour, "offhand": protocol.WindowIDOffHand} {
		t.Run(name, func(t *testing.T) {
			r, w := returnRig(t)
			r.unsent = map[uint32]bool{window: true}
			r.give(0, idCobblestone, 5)
			returnFails(t, r, NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), "did not send the inventory again")
		})
	}
}

func TestReturnTakesArmourOffIntoTheLastFreeSlot(t *testing.T) {
	r, _ := returnRig(t)
	r.give(0, idDirt, 1)
	r.give(mainSlots-1, idDirt, 1)
	if got, ok := freeSlot(r.self()); !ok || got != mainSlots-2 {
		t.Errorf("free slot %d, %v", got, ok)
	}
}

func TestReturnCountsWhatItPutAwayBeforeAnInterruption(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idCobblestone, 64)
	r.give(1, idCobblestone, 64)
	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}).(*ReturnInventory)
	for i := 0; ; i++ {
		if d, ok := s.step.(*Deposit); ok && d.moved > 0 {
			break
		}
		if st, err := s.Step(context.Background(), r); st != Running || i > 1000 {
			t.Fatalf("status %v, err %v before a stack moved", st, err)
		}
	}
	s.Stop(r)
	s.Resume()
	// The stack that went in is back, and one more: as much again as was
	// held only together with what had already been put away.
	for slot := range 3 {
		r.give(slot, idCobblestone, 64)
	}
	returnFails(t, r, s, "came back")
	if got := stored(r.chestFor(chestPos))[idCobblestone]; got > 128 {
		t.Errorf("the chest took %d", got)
	}
}

// A kit handed back while its stack is still going in must not be put away
// with it.
func TestDepositTakesNoMoreThanItWasAskedFor(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idCobblestone, 5)
	d := NewDepositChest(w, r.self, chestPos, "cobblestone", 5)
	r.onTick = func() {
		// Fewer than went in, so the inventory still shows the deposit.
		if r.inv[0].count == 0 && r.inv[1].count == 0 {
			r.give(1, idCobblestone, 3)
		}
	}
	st, err := r.run(d, 2000)
	if got := stored(r.chestFor(chestPos))[idCobblestone]; got != 5 {
		t.Errorf("the chest took %d, status %v, err %v", got, st, err)
	}
}

// The server keeps what was left in a table's grid until a table is opened
// again, so the return has to make that trip before it can be done.
func TestReturnTakesBackWhatATableKept(t *testing.T) {
	for name, c := range map[string]struct {
		table, stuck, late bool
		fails              string
	}{
		"a table near the chest":  {table: true},
		"a table that lists late": {table: true, late: true},
		"no table":                {fails: "no table is near"},
		"the server refuses":      {table: true, stuck: true, fails: "crafting grid"},
	} {
		t.Run(name, func(t *testing.T) {
			r, w := returnRig(t)
			if c.table {
				w[protocol.BlockPos{chestPos.X(), chestPos.Y(), chestPos.Z() + 2}] = craftingTable
			}
			s := newShop(r)
			r.onTick = nil
			s.stuck, s.late = c.stuck, c.late
			s.tableGrid = []slotStack{{idCobblestone, 3, 90}}
			r.give(0, idDirt, 2)
			skill := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
			st, err := Running, error(nil)
			for i := 0; i < 5000 && st == Running; i++ {
				st, err = skill.Step(context.Background(), s)
			}
			if c.fails != "" {
				if st != Failed || err == nil || !strings.Contains(err.Error(), c.fails) {
					t.Fatalf("status %v, err %v", st, err)
				}
				return
			}
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v, carried %v", st, err, r.carried())
			}
			if got := stored(r.chestFor(chestPos))[idCobblestone]; got != 3 {
				t.Errorf("stored %d cobblestone, want 3", got)
			}
		})
	}
}

// A pickup on the way to the chest goes in with the rest, so the chests can
// hold twice what there was to begin with. Nothing of it is carried, so nothing
// has come back.
func TestReturnNamesNothingItDoesNotHold(t *testing.T) {
	r := &ReturnInventory{had: map[string]int{"cobblestone": 1}, put: map[string]int{"cobblestone": 2}}
	if got := r.cameBack(belief.Snapshot{}); got != "" {
		t.Errorf("%q came back", got)
	}
}

// tableTrip is a return with three cobblestone left in a table's grid, run
// until it has set out for the table.
func tableTrip(t *testing.T, table protocol.BlockPos) (*shop, *ReturnInventory) {
	t.Helper()
	r, w := returnRig(t)
	w[table] = craftingTable
	s := newShop(r)
	r.onTick = nil
	s.tableGrid = []slotStack{{idCobblestone, 3, 90}}
	r.give(0, idCobblestone, 2)
	ret := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}).(*ReturnInventory)
	for i := 0; i < 5000 && ret.table == nil; i++ {
		if st, err := ret.Step(context.Background(), s); st != Running {
			t.Fatalf("status %v, err %v before the trip", st, err)
		}
	}
	if ret.table == nil {
		t.Fatal("never set out for the table")
	}
	return s, ret
}

func finishReturn(t *testing.T, s *shop, ret *ReturnInventory) {
	t.Helper()
	st, err := Running, error(nil)
	for i := 0; i < 5000 && st == Running; i++ {
		st, err = ret.Step(context.Background(), s)
	}
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, carried %v", st, err, s.carried())
	}
	// The grid gives back more than was carried, which is not the server
	// handing the unit its items again.
	if got := stored(s.chestFor(chestPos))[idCobblestone]; got != 5 {
		t.Errorf("stored %d cobblestone, want 5", got)
	}
}

var (
	tableByTheChest = protocol.BlockPos{chestPos.X(), chestPos.Y(), chestPos.Z() + 2}
	// Two up is beyond the search round a chest, yet in reach of a unit there.
	tableOverhead = protocol.BlockPos{chestPos.X() - 1, chestPos.Y() + 2, chestPos.Z()}
)

func TestReturnWalksOnlyToATableOutOfReach(t *testing.T) {
	for name, c := range map[string]struct {
		at    protocol.BlockPos
		steps int
	}{
		"by the chest": {protocol.BlockPos{chestPos.X(), chestPos.Y(), chestPos.Z() + 5}, 2},
		"in reach":     {tableOverhead, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, ret := tableTrip(t, c.at)
			if got := len(ret.table.(*sequence).steps); got != c.steps {
				t.Errorf("%d steps, want %d", got, c.steps)
			}
			finishReturn(t, s, ret)
		})
	}
}

func TestReturnStoppedAtTheTableShutsIt(t *testing.T) {
	s, ret := tableTrip(t, tableByTheChest)
	for i := 0; i < 5000 && !s.atTable; i++ {
		ret.Step(context.Background(), s)
	}
	if !s.atTable {
		t.Fatal("the table never opened")
	}
	ret.Stop(s)
	if s.atTable {
		t.Error("the table was left open")
	}
}

func TestReturnResumedOnTheWayToTheTableGoesAgain(t *testing.T) {
	s, ret := tableTrip(t, tableByTheChest)
	ret.Resume()
	if ret.table != nil || ret.visited {
		t.Fatalf("the trip was not reset: %v, visited %v", ret.table, ret.visited)
	}
	finishReturn(t, s, ret)
}
