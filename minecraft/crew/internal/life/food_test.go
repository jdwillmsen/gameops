package life

import (
	"errors"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func foodRig(t *testing.T, hunger float32) (*rig, *[]*visit) {
	t.Helper()
	cfg := defaults
	cfg.FoodChest = &protocol.BlockPos{30, 0, 30}
	r := newRig(t, cfg, start)
	r.setHealth(20)
	r.setHunger(hunger)
	visits := &[]*visit{}
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 5}
		v.stock = func() { r.give(0, idBread, 4) }
		*visits = append(*visits, v)
		return v
	}
	return r, visits
}

func (r *rig) times(event string) (n int) {
	for _, l := range r.log.lines {
		if l.event == event {
			n++
		}
	}
	return n
}

// carry puts a stack in both what the unit sees and what it can click.
func (r *rig) carry(slot int, item int32, count int) {
	r.give(slot, item, count)
	r.a.Apply(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: protocol.ItemInstance{
		StackNetworkID: int32(500 + slot),
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: item}, Count: uint16(count)},
	}})
}

func TestAHungryUnitFetchesBreadAndEatsIt(t *testing.T) {
	r, visits := foodRig(t, 6)
	r.run(kitSettleTicks + 30)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d, want 1", len(*visits))
	}
	if !r.logged("food_fetched") || r.uses() == 0 {
		t.Errorf("uses = %d, log = %+v, want the bread fetched and eaten", r.uses(), r.log.lines)
	}
}

func TestAFetchInterruptsATask(t *testing.T) {
	r, _ := foodRig(t, 6)
	r.l.tick = 1
	r.l.Tending(r.tracker.Snapshot(), true)
	r.l.tick += kitSettleTicks
	if !r.l.Tending(r.tracker.Snapshot(), true) {
		t.Error("a starving unit was left to its task")
	}
}

func TestAFedUnitDoesNotFetch(t *testing.T) {
	r, visits := foodRig(t, 19)
	r.run(500)
	if len(*visits) != 0 {
		t.Errorf("visits = %d while fed", len(*visits))
	}
}

func TestAUnitWithNoFoodChestNeverFetches(t *testing.T) {
	r, visits := foodRig(t, 0)
	r.l.cfg.FoodChest = nil
	r.run(500)
	if len(*visits) != 0 {
		t.Errorf("visits = %d with no food chest", len(*visits))
	}
}

func TestAnEmptyFoodChestIsLoggedOnceAndLeftAlone(t *testing.T) {
	t.Parallel()
	r, visits := foodRig(t, 6)
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 3}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 30)
	r.run(kitEmptyBackoff - 100)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d inside the back-off, want 1", len(*visits))
	}
	if r.l.Tending(r.tracker.Snapshot(), false) {
		t.Error("the unit is held after finding the chest empty")
	}
	r.run(300)
	if len(*visits) != 2 || r.times("food_chest_empty") != 1 {
		t.Errorf("visits = %d, food_chest_empty lines = %d, want a second try and one line", len(*visits), r.times("food_chest_empty"))
	}
}

func TestAFailingFoodChestIsRetriedEverLessOften(t *testing.T) {
	r, visits := foodRig(t, 6)
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 3, failure: errors.New("no path to the chest")}
		*visits = append(*visits, v)
		return v
	}
	r.run(3000)
	if len(*visits) > 6 {
		t.Errorf("visits = %d in 3000 ticks, want a doubling back-off", len(*visits))
	}
	if n := r.times("food_fetch_failed"); n != 1 {
		t.Errorf("food_fetch_failed lines = %d, want 1", n)
	}
}

func TestBreadCarriedOffTheHotbarIsBroughtUpInsteadOfFetched(t *testing.T) {
	t.Parallel()
	r, visits := foodRig(t, 6)
	for slot := 0; slot < hotbarSlots; slot++ {
		r.carry(slot, idStoneSwrd, 1)
	}
	r.carry(20, idBread, 4)
	r.run(kitSettleTicks + 10)
	if len(*visits) != 0 {
		t.Errorf("visits = %d with bread in the pack", len(*visits))
	}
	asked := slices.ContainsFunc(r.out.got, func(pk packet.Packet) bool { _, ok := pk.(*packet.ItemStackRequest); return ok })
	if !asked {
		t.Errorf("no move to the hotbar was asked for, log = %+v", r.log.lines)
	}
}

func TestAFightClosesAFetch(t *testing.T) {
	r, visits := foodRig(t, 6)
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 1000}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 10)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d", len(*visits))
	}
	r.l.stopKit(r.a)
	if (*visits)[0].stopped != 1 || r.l.food.visit != nil {
		t.Errorf("stopped = %d, visit left = %v", (*visits)[0].stopped, r.l.food.visit != nil)
	}
}

func TestAFullPackIsReportedAsNoRoomNotAsAnEmptyChest(t *testing.T) {
	r, visits := foodRig(t, 6)
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 3, full: true}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 30)
	if r.times("food_no_room") != 1 || r.logged("food_chest_empty") {
		t.Errorf("log = %+v, want food_no_room only", r.log.lines)
	}
}

func TestAnEmptyChestIsLoggedAfterAFailedFetch(t *testing.T) {
	r, visits := foodRig(t, 6)
	r.l.makeFood = func() skill.Skill {
		v := &visit{r: r, ticks: 3}
		if len(*visits) == 0 {
			v.failure = errors.New("no path to the chest")
		}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + kitRetryBackoff + 100)
	if r.times("food_fetch_failed") != 1 || r.times("food_chest_empty") != 1 {
		t.Errorf("log = %+v, want one line of each", r.log.lines)
	}
}

func TestAHotbarMoveTheServerNeverAnswersIsGivenUp(t *testing.T) {
	t.Parallel()
	r, _ := foodRig(t, 6)
	for slot := 0; slot < hotbarSlots; slot++ {
		r.carry(slot, idStoneSwrd, 1)
	}
	r.carry(20, idBread, 4)
	r.run(kitSettleTicks + foodHoldLimit + 10)
	if r.l.food.bringing || r.l.Tending(r.tracker.Snapshot(), true) {
		t.Error("the unit is still kept off its task by the move")
	}
	if r.times("food_fetch_failed") != 1 {
		t.Errorf("log = %+v, want the move reported once", r.log.lines)
	}
}
