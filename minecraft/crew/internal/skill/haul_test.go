package skill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

var (
	srcA    = protocol.BlockPos{3, 1, 3}
	srcB    = protocol.BlockPos{3, 1, 9}
	storage = protocol.BlockPos{10, 1, 6}
)

func haulWorld() simWorld {
	w := flatWorld(14)
	for _, p := range []protocol.BlockPos{srcA, srcB, storage} {
		w[p] = "chest"
	}
	return w
}

func haulRig(t *testing.T, w simWorld) *rig {
	r := newRig(t, w, feetAt(6, 1, 6))
	r.give(0, idWoodenPick, 1)
	return r
}

func (r *rig) stored(pos protocol.BlockPos, item int32) int {
	n := 0
	for _, s := range r.chestFor(pos) {
		if s.item == item {
			n += s.count
		}
	}
	return n
}

func TestHaulWaitsForItemsToAppear(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.fillAt(300, srcA, 0, slotStack{idCobblestone, 16, 700})
	r.fillAt(300, srcB, 0, slotStack{idOakLog, 16, 701})
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA, srcB}, storage, map[string]int{"cobblestone": 16, "oak_log": 16})
	if err := h.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := r.run(h, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.stored(storage, idCobblestone); got != 16 {
		t.Errorf("stored cobblestone = %d", got)
	}
	if got := r.stored(storage, idOakLog); got != 16 {
		t.Errorf("stored logs = %d", got)
	}
	if r.ticks < 300 {
		t.Errorf("finished after %d ticks, before the items existed", r.ticks)
	}
	if open, _, _ := r.Container(); open || !r.chestClosed {
		t.Error("a chest was left open")
	}
	if p, ok := h.(interface{ Progress() int }); !ok || p.Progress() != 32 {
		t.Errorf("progress = %v, want 32", p)
	}
}

func TestHaulMakesSeveralTripsWhenItemsExceedOneLoad(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	for i := 1; i <= 26; i++ {
		r.give(i, idDirt, 1)
	}
	for i := 0; i < 5; i++ {
		r.chestFor(srcA)[i] = slotStack{idCobblestone, 64, int32(800 + i)}
		r.chestFor(srcB)[i] = slotStack{idOakLog, 64, int32(820 + i)}
	}
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA, srcB}, storage, map[string]int{"cobblestone": 320, "oak_log": 320})
	st, err := r.run(h, 20000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.places < 2 {
		t.Errorf("deposits = %d, want at least two", r.places)
	}
	if r.stored(storage, idCobblestone) != 320 || r.stored(storage, idOakLog) != 320 {
		t.Errorf("stored %d cobblestone, %d logs", r.stored(storage, idCobblestone), r.stored(storage, idOakLog))
	}
	if r.have("dirt") != 26 || r.have("wooden_pickaxe") != 1 {
		t.Errorf("the unit's own items changed: dirt %d, pickaxe %d", r.have("dirt"), r.have("wooden_pickaxe"))
	}
}

func TestWithdrawRetriesAfterARejection(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.chestFor(srcA)[0] = slotStack{idCobblestone, 16, 700}
	r.takeStatus = []uint8{49}
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA}, storage, map[string]int{"cobblestone": 16})
	st, err := r.run(h, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.takes != 2 || r.stored(storage, idCobblestone) != 16 {
		t.Errorf("takes %d, stored %d", r.takes, r.stored(storage, idCobblestone))
	}
}

func TestHaulFailsAfterThreeRejectionsWithoutCoordinates(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.chestFor(srcA)[0] = slotStack{idCobblestone, 16, 700}
	r.takeStatus = []uint8{49, 49, 49}
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA}, storage, map[string]int{"cobblestone": 16})
	st, err := r.run(h, 4000)
	if st != Failed || err == nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if strings.ContainsAny(err.Error(), "0123456789") {
		t.Errorf("reason %q carries digits", err)
	}
	if r.takes != 3 {
		t.Errorf("takes = %d, want 3", r.takes)
	}
	if open, _, _ := r.Container(); open {
		t.Error("a chest was left open")
	}
}

func TestWithdrawFromAnEmptyChestIsDone(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	log := &capture{}
	s := NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16}, WithLogger(log))
	st, err := r.run(s, 600)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.requests != 0 || !r.chestClosed {
		t.Errorf("requests %d, closed %v", r.requests, r.chestClosed)
	}
	if len(log.lines) != 1 || log.lines[0].event != "chest_contents" {
		t.Fatalf("log = %+v", log.lines)
	}
	for k := range log.lines[0].fields {
		if k != "items" {
			t.Errorf("logged field %q", k)
		}
	}
}

func TestWithdrawTakesOnlyWhatIsWantedIntoFreeSlots(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.give(1, idCobblestone, 60)
	r.chestFor(srcA)[0] = slotStack{idDirt, 9, 700}
	r.chestFor(srcA)[1] = slotStack{idCobblestone, 30, 701}
	s := NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 20})
	if st, err := r.run(s, 600); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("cobblestone") != 80 || r.have("dirt") != 0 || r.stored(srcA, idCobblestone) != 10 {
		t.Errorf("cobblestone %d, dirt %d, left %d", r.have("cobblestone"), r.have("dirt"), r.stored(srcA, idCobblestone))
	}
	if r.inv[0].item != idWoodenPick {
		t.Error("the tool slot was displaced")
	}
}

func TestHaulStopClosesAnOpenChest(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.chestFor(srcA)[0] = slotStack{idCobblestone, 16, 700}
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA}, storage, map[string]int{"cobblestone": 16})
	for i := 0; i < 2000; i++ {
		if open, _, _ := r.Container(); open {
			break
		}
		if st, err := h.Step(context.Background(), r); st != Running {
			t.Fatalf("ended early: %v %v", st, err)
		}
	}
	if open, _, _ := r.Container(); !open {
		t.Fatal("the chest never opened")
	}
	h.(Stopper).Stop(r)
	if open, _, _ := r.Container(); open || !r.chestClosed {
		t.Error("the chest is still open after Stop")
	}
}

func TestWithdrawOneOfTakesTheBestPresentItemAndABudgetOfFood(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	c := r.chestFor(srcA)
	c[0] = slotStack{300, 1, 700} // wooden sword
	c[1] = slotStack{343, 6, 701} // stone swords
	c[2] = slotStack{idCobblestone, 5, 702}
	c[3] = slotStack{340, 64, 703} // bread
	swords := OneOf(1, "iron_sword", "stone_sword", "wooden_sword")
	s := NewWithdrawChest(w, r.self, srcA, nil, swords, OneOf(8, "bread"))
	if st, err := r.run(s, 900); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("stone_sword") != 1 || r.have("wooden_sword") != 0 || r.have("bread") != 8 || r.have("cobblestone") != 0 {
		t.Errorf("stone %d wooden %d bread %d cobble %d", r.have("stone_sword"), r.have("wooden_sword"), r.have("bread"), r.have("cobblestone"))
	}
	if r.stored(srcA, 343) != 5 || r.stored(srcA, 340) != 56 {
		t.Errorf("left %d stone swords, %d bread", r.stored(srcA, 343), r.stored(srcA, 340))
	}
}

func TestWithdrawOneOfSpendsItsBudgetDownTheRanking(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	c := r.chestFor(srcA)
	c[0] = slotStack{340, 10, 700} // bread, before the better food in slot order
	c[1] = slotStack{341, 2, 701}  // cooked beef
	s := NewWithdrawChest(w, r.self, srcA, nil, OneOf(5, "cooked_beef", "bread"))
	if st, err := r.run(s, 900); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("cooked_beef") != 2 || r.have("bread") != 3 {
		t.Errorf("beef %d bread %d, want 2 and 3", r.have("cooked_beef"), r.have("bread"))
	}
}

func TestWithdrawIntoHotbarNeverLandsOffTheHotbar(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	for slot := 1; slot < 8; slot++ {
		r.give(slot, idCobblestone, 64)
	}
	r.give(20, 340, 10) // bread off the hotbar, which a plain withdraw would merge onto
	c := r.chestFor(srcA)
	c[0] = slotStack{343, 2, 700}  // stone swords
	c[1] = slotStack{340, 64, 701} // bread
	s := NewWithdrawChest(w, r.self, srcA, nil, OneOf(1, "stone_sword"), OneOf(8, "bread"), IntoHotbar())
	if st, err := r.run(s, 900); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.inv[8].item != 343 || r.inv[20].count != 10 || r.have("bread") != 10 {
		t.Errorf("slot 8 holds %d, off-hotbar bread %d, bread %d", r.inv[8].item, r.inv[20].count, r.have("bread"))
	}
	if !s.(*Withdraw).Full() || r.stored(srcA, 340) != 64 {
		t.Errorf("full=%v, bread left %d, want the bread left behind", s.(*Withdraw).Full(), r.stored(srcA, 340))
	}
}

func TestWithdrawWaitsForTheChestsChunkToArrive(t *testing.T) {
	w := haulWorld()
	delete(w, srcA)
	r := haulRig(t, w)
	r.chestFor(srcA)[0] = slotStack{idCobblestone, 16, 700}
	s := NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16})
	for i := 0; i < 40; i++ {
		before := r.ticks
		st, err := s.Step(context.Background(), r)
		if st != Running || err != nil {
			t.Fatalf("step %d: gave up on the chest before its chunk arrived: %v %v", i, st, err)
		}
		if sent := r.ticks - before; sent != 1 {
			t.Fatalf("step %d: sent %d inputs, want 1", i, sent)
		}
	}
	w[srcA] = "chest"
	st, err := r.run(s, 600)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("cobblestone"); got != 16 {
		t.Errorf("cobblestone = %d, want the chest's whole stack", got)
	}
	if open, _, _ := r.Container(); open || !r.chestClosed {
		t.Error("a chest was left open")
	}
	if r.ticks > 300 {
		t.Errorf("the visit took %d ticks; a chunk two seconds late must not cost the back-off", r.ticks)
	}
}

func TestWithdrawFailsALoadedNonChestWithoutWaiting(t *testing.T) {
	w := haulWorld()
	w[srcA] = "stone"
	r := haulRig(t, w)
	s := NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16})
	st, err := r.run(s, 400)
	if st != Failed || err == nil || err.Error() != "no chest at the target" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.ticks > 1 {
		t.Errorf("spent %d ticks on a block that was loaded all along", r.ticks)
	}
}

func TestWithdrawGivesUpWhenTheChestsChunkNeverArrives(t *testing.T) {
	w := haulWorld()
	delete(w, srcA)
	r := haulRig(t, w)
	s := NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16})
	st, err := r.run(s, chunkWaitTicks+100)
	if st != Failed || !errors.Is(err, ErrChestChunkNotLoaded) {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.ticks < chunkWaitTicks-1 || r.ticks > chunkWaitTicks {
		t.Errorf("gave up after %d ticks, want the %d-tick bound held", r.ticks, chunkWaitTicks)
	}
	if open, _, _ := r.Container(); open || !r.chestClosed {
		t.Error("a chest was left open")
	}
}

// watched reads a skill's Seen after every step, the way the runner does.
type watched struct {
	Skill
	views []ChestSeen
}

func (w *watched) Step(ctx context.Context, a Actuator) (Status, error) {
	st, err := w.Skill.Step(ctx, a)
	if v, ok := w.Skill.(Seer).Seen(); ok && (len(w.views) == 0 || w.views[len(w.views)-1].At != v.At) {
		w.views = append(w.views, v)
	}
	return st, err
}

func TestHaulReportsEveryChestItClosedNotOnlyTheDestination(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.fillAt(0, srcA, 0, slotStack{idCobblestone, 16, 700})
	r.fillAt(0, srcB, 0, slotStack{idCobblestone, 16, 701})
	h := &watched{Skill: NewHaul(w, r.self, []protocol.BlockPos{srcA, srcB}, storage, map[string]int{"cobblestone": 32})}
	if st, err := r.run(h, 6000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	got := make([]protocol.BlockPos, len(h.views))
	for i, v := range h.views {
		got[i] = v.Chest
	}
	if want := []protocol.BlockPos{srcA, srcB, storage}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("observed chests %v, want %v", got, want)
	}
	if first := h.views[0]; first.Items["cobblestone"] != 0 {
		t.Errorf("source A seen after the haul emptied it still holds %v", first.Items)
	}
}

var (
	helmets     = []string{"diamond_helmet", "iron_helmet"}
	chestplates = []string{"diamond_chestplate", "iron_chestplate"}
	bootsBest   = []string{"diamond_boots", "iron_boots"}
	gearNames   = []string{"diamond_helmet", "iron_helmet", "diamond_chestplate", "iron_chestplate", "diamond_boots", "iron_boots", "iron_pickaxe"}
)

func gearChest(r *rig) {
	c := r.chestFor(srcA)
	c[0] = slotStack{400, 1, 700}  // iron helmet
	c[1] = slotStack{404, 1, 701}  // diamond chestplate
	c[2] = slotStack{403, 1, 702}  // iron boots
	c[3] = slotStack{410, 1, 703}  // iron pickaxe
	c[4] = slotStack{402, 1, 704}  // iron leggings, not asked for
	c[5] = slotStack{401, 1, 705}  // iron chestplate, worse than the diamond one
	c[6] = slotStack{340, 64, 706} // bread
}

func TestWithdrawWearsTheArmourItTookAndKeepsTheHotbarFree(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	for slot := 0; slot < 8; slot++ {
		r.give(slot, idCobblestone, 64)
	}
	s := NewWithdrawChest(w, r.self, srcA, nil,
		IntoHotbar(), Anywhere(gearNames...), Wear(),
		OneOf(1, helmets...), OneOf(1, chestplates...), OneOf(1, bootsBest...), OneOf(1, "iron_pickaxe"), OneOf(4, "bread"))
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	snap := r.self()
	got := map[string]string{}
	for _, p := range snap.Armour {
		got[p.Slot] = p.Name
	}
	if got["helmet"] != "iron_helmet" || got["chest"] != "diamond_chestplate" || got["boots"] != "iron_boots" || len(got) != 3 {
		t.Errorf("worn = %v", got)
	}
	if r.have("iron_helmet")+r.have("diamond_chestplate")+r.have("iron_boots") != 0 {
		t.Error("a worn piece is also in the inventory")
	}
	if r.have("iron_pickaxe") != 1 || r.have("bread") != 4 || r.have("iron_leggings") != 0 || r.have("iron_chestplate") != 0 {
		t.Errorf("pickaxe %d bread %d leggings %d spare chestplate %d", r.have("iron_pickaxe"), r.have("bread"), r.have("iron_leggings"), r.have("iron_chestplate"))
	}
	for _, it := range snap.Inventory {
		if it.Name == "iron_pickaxe" && it.Slot < hotbarSlots {
			t.Errorf("the pickaxe took hotbar slot %d, which bread needed", it.Slot)
		}
	}
}

func TestWithdrawLeavesAPieceTheServerWillNotWearInTheInventory(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	r.refuseWear = true
	log := &capture{}
	s := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), Wear(), WithLogger(log), OneOf(1, helmets...))
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(r.self().Armour) != 0 || r.have("iron_helmet") != 1 {
		t.Errorf("armour %+v, helmets held %d", r.self().Armour, r.have("iron_helmet"))
	}
	if open, _, _ := r.Container(); open {
		t.Error("a window was left open")
	}
	if r.wearRequests != 1 {
		t.Errorf("wear requests = %d, want one per refused piece", r.wearRequests)
	}
	if got := wearEvents(log); !slices.Equal(got, []string{"kit_wear_sent", "kit_wear_rejected"}) {
		t.Errorf("logged %v", got)
	}
	for _, l := range log.lines {
		if l.event == "kit_wear_rejected" && l.fields["status"] != uint8(act.StatusBadSource) {
			t.Errorf("rejected fields = %v, want the server's status", l.fields)
		}
	}
}

func wearEvents(log *capture) []string {
	var out []string
	for _, l := range log.lines {
		if strings.HasPrefix(l.event, "kit_wear_") {
			out = append(out, l.event)
		}
	}
	return out
}

func TestWithdrawWearsACarriedPieceWithNothingToTake(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	r.give(0, 400, 1) // iron helmet
	log := &capture{}
	s := NewWithdrawChest(w, r.self, srcA, nil, Wear(), WithLogger(log))
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(r.self().Armour) != 1 || r.have("iron_helmet") != 0 {
		t.Errorf("armour %+v, helmets held %d", r.self().Armour, r.have("iron_helmet"))
	}
	if got := wearEvents(log); !slices.Equal(got, []string{"kit_wear_sent", "kit_wear_accepted"}) {
		t.Errorf("logged %v", got)
	}
	if open, _, _ := r.Container(); open {
		t.Error("a window was left open")
	}
}

func TestWithdrawFinishesWhenTheInventoryScreenDoesNotOpen(t *testing.T) {
	t.Parallel()
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	r.ignoreInventory = true
	log := &capture{}
	s := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), Wear(), WithLogger(log), OneOf(1, helmets...))
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.wearRequests != 0 || r.have("iron_helmet") != 1 {
		t.Errorf("wear requests %d, helmets held %d", r.wearRequests, r.have("iron_helmet"))
	}
	if got := wearEvents(log); !slices.Equal(got, []string{"kit_wear_no_screen"}) {
		t.Errorf("logged %v, want one try", got)
	}
	if open, _, _ := r.Container(); open {
		t.Error("a window was left open")
	}
}

// wearingAPiece is a visit with a carried helmet and nothing to take, so the
// only requests it sends are for wearing.
func wearingAPiece(t *testing.T) (*rig, *Withdraw, *capture) {
	t.Helper()
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	r.give(0, 400, 1) // iron helmet
	log := &capture{}
	return r, NewWithdrawChest(w, r.self, srcA, nil, Wear(), WithLogger(log)).(*Withdraw), log
}

func TestStoppingAWithdrawMidWearShutsTheInventory(t *testing.T) {
	r, s, log := wearingAPiece(t)
	r.dropResponses = true
	for i := 0; i < 1500 && r.requests == 0; i++ {
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v, err %v before the piece was asked for", st, err)
		}
	}
	if r.requests != 1 || !r.inventoryOpen {
		t.Fatalf("requests %d, inventory open %v, logged %v", r.requests, r.inventoryOpen, wearEvents(log))
	}
	s.Stop(r)
	if open, _, _ := r.Container(); open || r.inventoryOpen {
		t.Error("the inventory screen was left open")
	}
}

func TestWithdrawGivesUpOnAPieceTheServerNeverAnswers(t *testing.T) {
	r, s, log := wearingAPiece(t)
	r.dropResponses = true
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := wearEvents(log); !slices.Equal(got, []string{"kit_wear_sent", "kit_wear_no_answer"}) {
		t.Errorf("logged %v", got)
	}
	if open, _, _ := r.Container(); open || r.inventoryOpen {
		t.Error("the inventory screen was left open")
	}
}

func TestWithdrawFinishesWhenTheServerShutsTheInventory(t *testing.T) {
	r, s, log := wearingAPiece(t)
	r.onTick = func() {
		if r.inventoryOpen {
			r.inventoryOpen = false
			r.send(&packet.ContainerClose{WindowID: 0, ContainerType: 0xff, ServerSide: true})
		}
	}
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := wearEvents(log); !slices.Equal(got, []string{"kit_wear_screen_closed"}) {
		t.Errorf("logged %v", got)
	}
	if r.wearRequests != 0 || r.have("iron_helmet") != 1 {
		t.Errorf("wear requests %d, helmets held %d", r.wearRequests, r.have("iron_helmet"))
	}
}

func TestWithdrawWithoutWearOnlyCarriesThePiece(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	s := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), OneOf(1, helmets...))
	if st, err := r.run(s, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(r.self().Armour) != 0 || r.have("iron_helmet") != 1 {
		t.Errorf("armour %+v, helmets held %d", r.self().Armour, r.have("iron_helmet"))
	}
}

func TestWithdrawRetriesPiecesSkippedForRoomOnceWearingFreesSlots(t *testing.T) {
	t.Parallel()
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	for slot := 1; slot < 35; slot++ {
		r.give(slot, idCobblestone, 64)
	}
	// Slot 35 is the only one free; slot 0 holds the pick.
	s := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), Wear(), OneOf(1, helmets...), OneOf(1, bootsBest...))
	if st, err := r.run(s, 2500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	got := map[string]bool{}
	for _, p := range r.self().Armour {
		got[p.Slot] = true
	}
	if !got["helmet"] || !got["boots"] {
		t.Errorf("worn = %v, want both pieces", got)
	}
}

// A rejected stack ends a visit before it wears anything, and the visit after
// it no longer asks for what is already carried.
func TestWithdrawWearsAPieceAnEarlierRejectedVisitLeftCarried(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	gearChest(r)
	r.takeStatus = []uint8{0, act.StatusBadSource}
	first := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), Wear(), OneOf(1, helmets...), OneOf(1, bootsBest...))
	if _, err := r.run(first, 1500); !errors.Is(err, ErrSourceRejected) {
		t.Fatalf("err = %v, want a rejected stack", err)
	}
	if r.have("iron_helmet") != 1 || len(r.self().Armour) != 0 {
		t.Fatalf("armour %+v, helmets held %d, want the helmet carried", r.self().Armour, r.have("iron_helmet"))
	}
	next := NewWithdrawChest(w, r.self, srcA, nil, IntoHotbar(), Anywhere(gearNames...), Wear(), OneOf(1, bootsBest...))
	if st, err := r.run(next, 1500); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	got := map[string]bool{}
	for _, p := range r.self().Armour {
		got[p.Slot] = true
	}
	if !got["helmet"] || !got["boots"] {
		t.Errorf("worn = %v, want the helmet and the boots", got)
	}
}

func TestAHaulDoesNotListTheChestsItVisits(t *testing.T) {
	w := haulWorld()
	r := haulRig(t, w)
	r.chestFor(srcA)[0] = slotStack{idCobblestone, 16, 700}
	log := &capture{}
	h := NewHaul(w, r.self, []protocol.BlockPos{srcA}, storage, map[string]int{"cobblestone": 16}, WithLogger(log))
	st, err := r.run(h, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	for _, l := range log.lines {
		if l.event == "chest_contents" {
			t.Errorf("logged %v", l.fields)
		}
	}
}
