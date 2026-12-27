package skill

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

var furnacePos = protocol.BlockPos{12, 1, 10}

// furnaceSim is a furnace the rig's server does not know about: it opens a
// window on a click, moves stacks as item stack requests ask, cooks one item
// per cookTicks while it has fuel and shuts when told. It answers from the
// rig's tick hook, outside the actuator's lock, because replies call back into
// it.
type furnaceSim struct {
	r      *rig
	pos    protocol.BlockPos
	slots  [3]slotStack
	window byte
	open   bool
	queue  []packet.Packet
	// Cooking state: ticks into the current item and ticks of fuel left.
	progress int
	burn     int
	// ignoreOpens swallows the first n clicks; refuse answers every request
	// with this status when non-zero.
	ignoreOpens int
	refuse      uint8
	// stall stops the furnace cooking, as one with no fuel does; cookCap
	// stops it once that many items are made, as a slow one does.
	stall   bool
	cookCap int
	clicks  int
	opens   int
	cooked  int
	recipes map[int32]int32
	fuels   map[int32]int
}

func newFurnaceSim(r *rig) *furnaceSim {
	f := &furnaceSim{r: r, pos: furnacePos, window: 30,
		recipes: map[int32]int32{idRawIron: idIronIngot},
		fuels:   map[int32]int{idCoal: 1600, idCharcoal: 1600, idOakPlanks: 300}}
	r.world[furnacePos] = "furnace"
	r.onWrite = f.intercept
	r.onTick = f.tick
	return f
}

func (f *furnaceSim) intercept(pk packet.Packet) bool {
	switch p := pk.(type) {
	case *packet.InventoryTransaction:
		if u, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok && u.BlockPosition == f.pos {
			f.queue = append(f.queue, pk)
			return true
		}
	case *packet.ItemStackRequest:
		if f.open {
			for _, req := range p.Requests {
				if f.furnaceAction(req.Actions[0]) {
					f.queue = append(f.queue, pk)
					return true
				}
			}
		}
	case *packet.ContainerClose:
		if p.WindowID == f.window {
			f.queue = append(f.queue, pk)
		}
	}
	return false
}

func isFurnaceContainer(id byte) bool {
	return id == protocol.ContainerFurnaceIngredient || id == protocol.ContainerFurnaceFuel || id == protocol.ContainerFurnaceResult
}

func (f *furnaceSim) furnaceAction(a protocol.StackRequestAction) bool {
	switch v := a.(type) {
	case *protocol.PlaceStackRequestAction:
		return isFurnaceContainer(v.Destination.Container.ContainerID)
	case *protocol.TakeStackRequestAction:
		return isFurnaceContainer(v.Source.Container.ContainerID)
	}
	return false
}

func (f *furnaceSim) tick() {
	queue := f.queue
	f.queue = nil
	for _, pk := range queue {
		switch p := pk.(type) {
		case *packet.InventoryTransaction:
			f.click()
		case *packet.ItemStackRequest:
			for _, req := range p.Requests {
				f.request(req)
			}
		case *packet.ContainerClose:
			f.open = false
		}
	}
	f.cook()
}

func (f *furnaceSim) click() {
	if f.clicks++; f.clicks <= f.ignoreOpens {
		return
	}
	f.opens++
	f.window++
	f.open = true
	f.r.send(&packet.ContainerOpen{WindowID: f.window, ContainerType: 2, ContainerPosition: f.pos})
	content := make([]protocol.ItemInstance, 3)
	for i, s := range f.slots {
		content[i] = instance(s)
	}
	f.r.send(&packet.InventoryContent{WindowID: uint32(f.window), Content: content})
}

func (f *furnaceSim) reply(id int32, status uint8, infos ...protocol.StackResponseContainerInfo) {
	f.r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: status, RequestID: id, ContainerInfo: infos}}})
}

func (f *furnaceSim) slotOf(container byte) int {
	switch container {
	case protocol.ContainerFurnaceIngredient:
		return 0
	case protocol.ContainerFurnaceFuel:
		return 1
	}
	return 2
}

func (f *furnaceSim) request(req protocol.ItemStackRequest) {
	if f.refuse != 0 {
		f.reply(req.RequestID, f.refuse)
		return
	}
	switch v := req.Actions[0].(type) {
	case *protocol.PlaceStackRequestAction:
		dstIdx := f.slotOf(v.Destination.Container.ContainerID)
		src, dst := &f.r.inv[v.Source.Slot], &f.slots[dstIdx]
		n := int(v.Count)
		switch {
		case dstIdx == 2:
			f.reply(req.RequestID, 1)
			return
		case src.id != v.Source.StackNetworkID || src.count < n:
			f.reply(req.RequestID, 49)
			return
		case dstIdx == 1 && f.burn > 0:
			// The real server: a lit furnace has burnt the stack the unit
			// quotes before the unit hears of it.
			f.reply(req.RequestID, 50)
			return
		case dst.count > 0 && dst.item != src.item:
			f.reply(req.RequestID, 1)
			return
		}
		if dst.count == 0 {
			*dst = slotStack{item: src.item, id: src.id}
			if n < src.count {
				f.r.nextID++
				dst.id = f.r.nextID
			}
		}
		dst.count += n
		src.count -= n
		if src.count == 0 {
			*src = slotStack{}
		}
		// The answer carries the new counts of both slots and no slot update
		// follows it, as the real server's does not for requests the unit issues.
		f.reply(req.RequestID, 0,
			protocol.StackResponseContainerInfo{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: v.Source.Slot, Count: byte(src.count), StackNetworkID: src.id}},
			},
			protocol.StackResponseContainerInfo{
				Container: protocol.FullContainerName{ContainerID: v.Destination.Container.ContainerID},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: v.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id}},
			})
	case *protocol.TakeStackRequestAction:
		srcIdx := f.slotOf(v.Source.Container.ContainerID)
		src, dst := &f.slots[srcIdx], &f.r.inv[v.Destination.Slot]
		n := int(v.Count)
		switch {
		case src.count < n || src.id != v.Source.StackNetworkID:
			f.reply(req.RequestID, 49)
			return
		case dst.count > 0 && (dst.item != src.item || dst.id != v.Destination.StackNetworkID):
			f.reply(req.RequestID, 1)
			return
		}
		moved := slotStack{item: src.item, id: src.id}
		if n < src.count {
			f.r.nextID++
			moved.id = f.r.nextID
		}
		if dst.count == 0 {
			*dst = moved
		}
		dst.count += n
		src.count -= n
		left := *src
		if src.count == 0 {
			*src = slotStack{}
		}
		f.reply(req.RequestID, 0,
			protocol.StackResponseContainerInfo{
				Container: protocol.FullContainerName{ContainerID: v.Source.Container.ContainerID},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: v.Source.Slot, Count: byte(src.count), StackNetworkID: left.id}},
			},
			protocol.StackResponseContainerInfo{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: v.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id}},
			})
	}
}

// cook advances the fire by a tick.
func (f *furnaceSim) cook() {
	if f.stall || (f.cookCap > 0 && f.cooked >= f.cookCap) {
		return
	}
	out, can := f.recipes[f.slots[0].item]
	can = can && f.slots[0].count > 0 && (f.slots[2].count == 0 || f.slots[2].item == out)
	if f.burn == 0 {
		if !can || f.slots[1].count == 0 {
			f.progress = 0
			return
		}
		f.burn = f.fuels[f.slots[1].item]
		if f.slots[1].count--; f.slots[1].count == 0 {
			f.slots[1] = slotStack{}
		}
		f.sync(1)
	}
	f.burn--
	f.light()
	if !can {
		f.progress = 0
		return
	}
	if f.progress++; f.progress < cookTicks {
		return
	}
	f.progress = 0
	if f.slots[2].count == 0 {
		f.r.nextID++
		f.slots[2] = slotStack{item: out, id: f.r.nextID}
	}
	f.slots[2].count++
	if f.slots[0].count--; f.slots[0].count == 0 {
		f.slots[0] = slotStack{}
	}
	f.cooked++
	f.sync(0)
	f.sync(2)
}

// light shows the fire in the block, as the server does.
func (f *furnaceSim) light() {
	switch f.r.world[f.pos] {
	case "furnace", "lit_furnace":
		f.r.world[f.pos] = "furnace"
		if f.burn > 0 {
			f.r.world[f.pos] = "lit_furnace"
		}
	}
}

// sync tells an open window about a slot that changed.
func (f *furnaceSim) sync(i int) {
	if f.open {
		f.r.send(&packet.InventorySlot{WindowID: uint32(f.window), Slot: uint32(i), NewItem: instance(f.slots[i])})
	}
}

func smeltWorld() simWorld {
	w := simWorld{}
	w.platform(0, 30, 0, 30)
	return w
}

func smeltRig(t *testing.T) (*rig, simWorld, *furnaceSim) {
	t.Helper()
	w := smeltWorld()
	r := newRig(t, w, feetAt(8, 1, 10))
	return r, w, newFurnaceSim(r)
}

func newSmelt(t *testing.T, w simWorld, r *rig, input string, qty int, log *capture) Skill {
	t.Helper()
	var opts []Option
	if log != nil {
		opts = append(opts, WithLogger(log))
	}
	s, err := NewSmelt(w, r.self, furnacePos, input, qty, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSmeltLoadsWaitsAndCollects(t *testing.T) {
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 8)
	r.give(1, idCoal, 4)
	log := &capture{}
	s := newSmelt(t, w, r, "raw_iron", 8, log)
	if err := s.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("iron_ingot"); got != 8 {
		t.Errorf("iron ingots = %d, want 8", got)
	}
	if got := r.have("raw_iron"); got != 0 {
		t.Errorf("raw iron left = %d", got)
	}
	// Eight items need 16 half-smelts: one coal.
	if got := r.have("coal"); got != 3 {
		t.Errorf("coal left = %d, want 3 (one burnt)", got)
	}
	if p := s.(Progresser).Progress(); p != 8 {
		t.Errorf("progress = %d, want 8", p)
	}
	if f.opens != 2 {
		t.Errorf("the furnace was opened %d times, want once to load and once to collect", f.opens)
	}
	if open, _, _ := r.Container(); open {
		t.Error("the furnace window was left open")
	}
}

func TestSmeltPlacesTheFurnaceFirst(t *testing.T) {
	r, w, f := smeltRig(t)
	delete(w, furnacePos)
	w[furnacePos] = "air"
	f.pos = furnacePos
	r.give(0, idRawIron, 2)
	r.give(1, idCoal, 1)
	r.give(2, idFurnaceItem, 1)
	extraBlocks["furnace"] = idFurnaceItem
	defer delete(extraBlocks, "furnace")
	// The sim only opens once the furnace stands; the placed block is "furnace".
	s := newSmelt(t, w, r, "raw_iron", 2, nil)
	st, err := r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	// Still lit: a coal outlasts the two items.
	if w[furnacePos] != "lit_furnace" {
		t.Errorf("the furnace cell is %q", w[furnacePos])
	}
	if r.have("furnace") != 0 {
		t.Error("the furnace item was not spent")
	}
	if got := r.have("iron_ingot"); got != 2 {
		t.Errorf("iron ingots = %d, want 2", got)
	}
}

func TestSmeltReadyNamesWhatIsMissing(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(r *rig)
		want string
	}{
		{"no ore", func(r *rig) { r.give(1, idCoal, 4) }, "no raw_iron in inventory"},
		{"too little ore", func(r *rig) { r.give(0, idRawIron, 3); r.give(1, idCoal, 4) }, "no raw_iron in inventory"},
		{"no fuel", func(r *rig) { r.give(0, idRawIron, 4) }, "no fuel in inventory"},
	} {
		r, w, _ := smeltRig(t)
		delete(w, furnacePos)
		c.set(r)
		err := newSmelt(t, w, r, "raw_iron", 4, nil).Ready(r.self())
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	r, w, f := smeltRig(t)
	delete(w, f.pos)
	r.give(0, idRawIron, 4)
	r.give(1, idOakPlanks, 2)
	if err := newSmelt(t, w, r, "raw_iron", 4, nil).Ready(r.self()); err == nil || err.Error() != "no fuel in inventory" {
		t.Errorf("too little fuel for a furnace not yet placed: err = %v", err)
	}
	r.give(1, idCoal, 4)
	if err := newSmelt(t, w, r, "raw_iron", 4, nil).Ready(r.self()); err == nil || err.Error() != "no furnace in inventory" {
		t.Errorf("no furnace: err = %v", err)
	}
}

func TestNewSmeltRefusesWhatAFurnaceDoesNotMake(t *testing.T) {
	r, w, _ := smeltRig(t)
	if _, err := NewSmelt(w, r.self, furnacePos, "diamond", 1); err == nil {
		t.Error("smelting a diamond was accepted")
	}
	for _, q := range []int{0, -1, 65} {
		if _, err := NewSmelt(w, r.self, furnacePos, "raw_iron", q); err == nil {
			t.Errorf("qty %d was accepted", q)
		}
	}
}

func TestSmeltBurnsWoodWhenThereIsNoCoal(t *testing.T) {
	r, w, _ := smeltRig(t)
	r.give(0, idRawIron, 3)
	r.give(1, idOakPlanks, 8)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 3, nil), 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	// Three items are six half-smelts: two planks.
	if got := r.have("oak_planks"); got != 6 {
		t.Errorf("planks left = %d, want 6", got)
	}
}

func TestSmeltClicksAgainWhenTheFirstClickIsSwallowed(t *testing.T) {
	r, w, f := smeltRig(t)
	f.ignoreOpens = 1
	r.give(0, idRawIron, 1)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 1, nil), 6000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("iron_ingot") != 1 {
		t.Error("no ingot")
	}
}

func TestSmeltFailsWhenTheFurnaceNeverMakesAnything(t *testing.T) {
	r, w, f := smeltRig(t)
	f.stall = true
	r.give(0, idRawIron, 1)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 1, nil), 6000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "made no iron_ingot") {
		t.Fatalf("status %v, err %v, want a failure naming the missing ingot", st, err)
	}
	if open, _, _ := r.Container(); open {
		t.Error("the window was left open on failure")
	}
}

func TestSmeltFailsWhenTheServerRefusesTheLoad(t *testing.T) {
	r, w, f := smeltRig(t)
	f.refuse = 57
	r.give(0, idRawIron, 1)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 1, nil), 2000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "status 57") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if open, _, _ := r.Container(); open {
		t.Error("the window was left open on failure")
	}
}

func TestSmeltFailsOnAFurnaceHoldingSomethingElse(t *testing.T) {
	r, w, f := smeltRig(t)
	r.nextID++
	f.slots[0] = slotStack{item: idCobblestone, count: 4, id: r.nextID}
	r.give(0, idRawIron, 1)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 1, nil), 2000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "holds something else") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestSmeltResumesAfterAFightWithoutLoadingTwice(t *testing.T) {
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 4)
	r.give(1, idCoal, 2)
	s := newSmelt(t, w, r, "raw_iron", 4, nil)
	// Run until the furnace is loaded and the unit is waiting.
	for i := 0; f.slots[0].count == 0 || f.open; i++ {
		if i > 2000 {
			t.Fatal("never loaded")
		}
		if st, err := s.Step(t.Context(), r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}
	for i := 0; s.(*Smelt).phase != smCook; i++ {
		if i > 200 {
			t.Fatal("never started cooking")
		}
		s.Step(t.Context(), r)
	}
	s.(Stopper).Stop(r)
	s.(Resumer).Resume()
	st, err := r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("iron_ingot"); got != 4 {
		t.Errorf("iron ingots = %d, want 4", got)
	}
	if got := r.have("coal"); got != 1 {
		t.Errorf("coal left = %d, want 1: one burnt, none loaded twice", got)
	}
}

func TestFuelForPicksTheCheapestSufficientFuel(t *testing.T) {
	inv := func(items ...[2]any) belief.Snapshot {
		var s belief.Snapshot
		for i, it := range items {
			s.Inventory = append(s.Inventory, belief.Item{Slot: i, Name: it[0].(string), Count: it[1].(int)})
		}
		return s
	}
	cases := []struct {
		name     string
		snap     belief.Snapshot
		qty      int
		wantItem string
		wantN    int
		wantOK   bool
	}{
		{"charcoal before coal", inv([2]any{"coal", 8}, [2]any{"charcoal", 8}), 8, "charcoal", 1, true},
		{"coal before wood", inv([2]any{"oak_planks", 64}, [2]any{"coal", 3}), 8, "coal", 1, true},
		{"eight items, one coal", inv([2]any{"coal", 5}), 8, "coal", 1, true},
		{"nine items, two coal", inv([2]any{"coal", 5}), 9, "coal", 2, true},
		{"a stack too small is passed over", inv([2]any{"coal", 1}, [2]any{"oak_planks", 12}), 16, "oak_planks", 11, true},
		{"planks are one and a half smelts", inv([2]any{"oak_planks", 64}), 3, "oak_planks", 2, true},
		{"the input is never burnt", inv([2]any{"oak_log", 64}), 4, "", 0, false},
		{"a tool is no fuel", inv([2]any{"wooden_pickaxe", 1}), 1, "", 0, false},
		{"nothing at all", inv(), 1, "", 0, false},
	}
	for _, c := range cases {
		input := "raw_iron"
		if c.name == "the input is never burnt" {
			input = "oak_log"
		}
		item, n, ok := FuelFor(c.snap, input, c.qty)
		if item != c.wantItem || n != c.wantN || ok != c.wantOK {
			t.Errorf("%s: got %q x%d ok=%v, want %q x%d ok=%v", c.name, item, n, ok, c.wantItem, c.wantN, c.wantOK)
		}
	}
}

func TestSmeltOutputsAreClosedAndSorted(t *testing.T) {
	if out, ok := SmeltOutput("raw_iron"); !ok || out != "iron_ingot" {
		t.Errorf("raw_iron -> %q %v", out, ok)
	}
	if _, ok := SmeltOutput("diamond"); ok {
		t.Error("diamond smelts")
	}
	in := SmeltInputs()
	for i := 1; i < len(in); i++ {
		if in[i-1] >= in[i] {
			t.Errorf("inputs not sorted at %d: %v", i, in)
		}
	}
}

// The furnace is slow: when the unit comes back for five it holds three. The
// server answers the take with the count left and sends no slot update, so the
// window must follow the answer or the unit takes again against a stack ID the
// server has retired and the task fails.
func TestSmeltCollectsInRoundsWhenTheFurnaceIsShort(t *testing.T) {
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 5)
	r.give(1, idCoal, 4)
	f.cookCap = 3
	prev := r.onTick
	r.onTick = func() {
		prev()
		// The unit has taken the three and left: the furnace carries on.
		if f.cookCap > 0 && f.opens >= 2 && !f.open && f.slots[2].count == 0 {
			f.cookCap = 0
		}
	}
	log := &capture{}
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 5, log), 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("iron_ingot"); got != 5 {
		t.Errorf("iron ingots = %d, want 5", got)
	}
	if len(events(log, "smelt_wait")) == 0 {
		t.Error("the unit never waited for the rest")
	}
}

func TestFuelForKeepingLeavesWhatTheToolsNeed(t *testing.T) {
	inv := func(items ...[2]any) belief.Snapshot {
		var s belief.Snapshot
		for i, it := range items {
			s.Inventory = append(s.Inventory, belief.Item{Slot: i, Name: it[0].(string), Count: it[1].(int)})
		}
		return s
	}
	keep := map[string]int{"stick": 5}
	cases := []struct {
		name     string
		snap     belief.Snapshot
		wantItem string
		wantOK   bool
	}{
		{"only the handle sticks", inv([2]any{"stick", 5}), "", false},
		{"sticks beyond the handles burn", inv([2]any{"stick", 24}), "stick", true},
		{"planks burn when the sticks are kept", inv([2]any{"stick", 5}, [2]any{"oak_planks", 8}), "oak_planks", true},
		{"coal is still first", inv([2]any{"stick", 24}, [2]any{"coal", 2}), "coal", true},
	}
	for _, c := range cases {
		item, _, ok := FuelForKeeping(c.snap, "raw_iron", 8, keep)
		if item != c.wantItem || ok != c.wantOK {
			t.Errorf("%s: got %q ok=%v, want %q ok=%v", c.name, item, ok, c.wantItem, c.wantOK)
		}
	}
	// Without a keep list sticks are fuel, as before.
	if item, _, ok := FuelFor(inv([2]any{"stick", 24}), "raw_iron", 8); item != "stick" || !ok {
		t.Errorf("sticks without a keep list: %q ok=%v", item, ok)
	}
}

func TestSmeltWithKeptSticksReadyNamesNoFuel(t *testing.T) {
	r, w, _ := smeltRig(t)
	delete(w, furnacePos)
	r.give(0, idRawIron, 2)
	r.give(1, craftStickID, 5)
	s, err := NewSmelt(w, r.self, furnacePos, "raw_iron", 2, Keep(map[string]int{"stick": 5}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(r.self()); err == nil || err.Error() != "no fuel in inventory" {
		t.Errorf("Ready = %v, want no fuel in inventory", err)
	}
}

func TestSmeltLoadsFromSplitStacks(t *testing.T) {
	r, w, _ := smeltRig(t)
	r.give(0, idRawIron, 8)
	r.give(1, idRawIron, 8)
	r.give(2, idCoal, 1)
	r.give(3, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 16, nil), 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("iron_ingot"); got != 16 {
		t.Errorf("iron ingots = %d, want 16", got)
	}
}

// interruptWhen steps the smelt until cond holds, stops it as a fight would, lets
// the furnace burn for idle ticks and resumes.
func interruptWhen(t *testing.T, r *rig, s Skill, cond func() bool, idle int) {
	t.Helper()
	for i := 0; !cond(); i++ {
		if i > 2000 {
			t.Fatal("never reached the interrupt point")
		}
		if st, err := s.Step(t.Context(), r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}
	s.(Stopper).Stop(r)
	for range idle {
		if err := r.Tick(act.Input{}); err != nil {
			t.Fatal(err)
		}
	}
	s.(Resumer).Resume()
}

func TestSmeltResumesPartWayThroughSplitFuel(t *testing.T) {
	r, w, _ := smeltRig(t)
	r.give(0, idRawIron, 16)
	r.give(1, idCoal, 1)
	r.give(2, idCoal, 1)
	log := &capture{}
	s := newSmelt(t, w, r, "raw_iron", 16, log)
	interruptWhen(t, r, s, func() bool { return r.have("coal") == 1 }, 20)
	st, err := r.run(s, 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("iron_ingot"); got != 16 {
		t.Errorf("iron ingots = %d, want 16", got)
	}
	// The second coal goes in with the load, not once the first has burnt out.
	if len(events(log, "smelt_fire_out")) != 0 {
		t.Error("the furnace had to be lit again")
	}
}

func TestSmeltResumeDoesNotReloadWhatAlreadyCooked(t *testing.T) {
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 16)
	r.give(1, idCoal, 2)
	s := newSmelt(t, w, r, "raw_iron", 8, nil)
	interruptWhen(t, r, s, func() bool { return f.burn > 0 && s.(*Smelt).phase == smLoad }, 3*cookTicks)
	if f.cooked == 0 {
		t.Fatal("nothing cooked while the unit was away")
	}
	st, err := r.run(s, 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("raw_iron"); got != 8 {
		t.Errorf("raw iron left = %d, want 8: only the 8 asked for go in", got)
	}
}

func TestSmeltResumedBeforeItStartedStillPlacesTheFurnace(t *testing.T) {
	r, w, _ := smeltRig(t)
	w[furnacePos] = "air"
	r.give(0, idRawIron, 1)
	r.give(1, idCoal, 1)
	r.give(2, idFurnaceItem, 1)
	extraBlocks["furnace"] = idFurnaceItem
	defer delete(extraBlocks, "furnace")
	s := newSmelt(t, w, r, "raw_iron", 1, nil)
	s.(Resumer).Resume()
	st, err := r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestFuelForSkipsMoreThanTheSlotHolds(t *testing.T) {
	var s belief.Snapshot
	s.Inventory = []belief.Item{
		{Slot: 0, Name: "stick", Count: 64},
		{Slot: 1, Name: "stick", Count: 64},
	}
	if name, n, ok := FuelFor(s, "raw_iron", 64); ok {
		t.Errorf("FuelFor = %d %s, want none: the fuel slot holds 64", n, name)
	}
}

// stock puts a stack in one of the furnace's slots before the unit looks.
func (f *furnaceSim) stock(slot int, item int32, count int) {
	f.r.nextID++
	f.slots[slot] = slotStack{item: item, id: f.r.nextID, count: count}
}

func TestSmeltLeavesAnotherItemsResultAlone(t *testing.T) {
	r, w, f := smeltRig(t)
	f.stock(2, idCobblestone, 5)
	r.give(0, idRawIron, 8)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 8, nil), 12000)
	if st != Failed || err == nil || err.Error() != "the furnace's result slot holds something else" {
		t.Errorf("status %v, err %v", st, err)
	}
	if got := f.slots[2]; got.item != idCobblestone || got.count != 5 {
		t.Errorf("result slot = %+v, want the 5 cobblestone left there", got)
	}
	if f.slots[0].count != 0 || f.slots[1].count != 0 {
		t.Errorf("loaded %d ingredient and %d fuel, want nothing", f.slots[0].count, f.slots[1].count)
	}
	if r.have("raw_iron") != 8 || r.have("coal") != 1 || r.have("cobblestone") != 0 {
		t.Errorf("unit holds %d raw iron, %d coal, %d cobblestone", r.have("raw_iron"), r.have("coal"), r.have("cobblestone"))
	}
}

func TestSmeltLeavesWhatAnotherPutInTheResultWhileItCooked(t *testing.T) {
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 4)
	r.give(1, idCoal, 1)
	s := newSmelt(t, w, r, "raw_iron", 4, nil)
	for i := 0; s.(*Smelt).phase != smCook; i++ {
		if i > 500 {
			t.Fatal("never started cooking")
		}
		if st, err := s.Step(t.Context(), r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}
	f.stall = true
	f.stock(2, idCobblestone, 5)
	st, err := r.run(s, 4000)
	if st != Failed || err == nil || err.Error() != "the furnace's result slot holds something else" {
		t.Errorf("status %v, err %v", st, err)
	}
	if f.slots[2].count != 5 || r.have("cobblestone") != 0 {
		t.Errorf("result slot holds %d and the unit took %d cobblestone", f.slots[2].count, r.have("cobblestone"))
	}
}

func TestSmeltCollectsItsOwnResultLeftByAnEarlierRun(t *testing.T) {
	r, w, f := smeltRig(t)
	f.stock(2, idIronIngot, 3)
	r.give(0, idRawIron, 8)
	r.give(1, idCoal, 1)
	st, err := r.run(newSmelt(t, w, r, "raw_iron", 8, nil), 12000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("iron_ingot") != 8 || r.have("raw_iron") != 3 {
		t.Errorf("unit holds %d ingots and %d raw iron, want 8 and 3", r.have("iron_ingot"), r.have("raw_iron"))
	}
}

func TestSmeltTopsUpFuelAlreadyInTheFurnace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		slot           int32
		in, qty        int
		fuel           int32
		stacks         []int
		unit           string
		spare          int
		keepsAlsoACoal bool
	}{
		{name: "one coal short", slot: idCoal, in: 1, qty: 16, fuel: idCoal, stacks: []int{4}, unit: "coal", spare: 3},
		{name: "exactly the missing coal", slot: idCoal, in: 1, qty: 16, fuel: idCoal, stacks: []int{1}, unit: "coal", spare: 0},
		{name: "from split stacks", slot: idCoal, in: 1, qty: 24, fuel: idCoal, stacks: []int{1, 1}, unit: "coal", spare: 0},
		{name: "the slot's planks, not the preferred coal", slot: idOakPlanks, in: 1, qty: 8, fuel: idOakPlanks, stacks: []int{8}, unit: "oak_planks", spare: 3, keepsAlsoACoal: true},
		{name: "enough already", slot: idCoal, in: 2, qty: 16, fuel: idCoal, stacks: []int{3}, unit: "coal", spare: 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, f := smeltRig(t)
			f.stock(1, c.slot, c.in)
			r.give(0, idRawIron, c.qty)
			for i, n := range c.stacks {
				r.give(1+i, c.fuel, n)
			}
			if c.keepsAlsoACoal {
				r.give(8, idCoal, 1)
			}
			s := newSmelt(t, w, r, "raw_iron", c.qty, nil)
			if err := s.Ready(r.self()); err != nil {
				t.Fatal(err)
			}
			st, err := r.run(s, 12000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			if got := r.have(c.unit); got != c.spare {
				t.Errorf("%s left = %d, want %d", c.unit, got, c.spare)
			}
			if c.keepsAlsoACoal && r.have("coal") != 1 {
				t.Errorf("coal left = %d, want 1", r.have("coal"))
			}
			if f.slots[1].count != 0 {
				t.Errorf("fuel left in the furnace = %d", f.slots[1].count)
			}
		})
	}
}

func TestSmeltLoadsNothingWhenTheFuelSlotCannotBeToppedUp(t *testing.T) {
	sticks := int32(idStick)
	for _, c := range []struct {
		name         string
		slot         int32
		in, qty      int
		give         func(r *rig)
		keep         map[string]int
		input, holds string
	}{
		{name: "another fuel the unit has none of", slot: idOakPlanks, in: 1, qty: 8,
			give: func(r *rig) { r.give(1, idCoal, 4) }, holds: "1 oak_planks"},
		{name: "too few of the same", slot: idCoal, in: 1, qty: 24,
			give: func(r *rig) { r.give(1, idCoal, 1); r.give(2, idOakPlanks, 40) }, holds: "1 coal"},
		{name: "more than a stack would hold", slot: sticks, in: 60, qty: 40,
			give: func(r *rig) { r.give(1, sticks, 40); r.give(2, idCoal, 8) }, holds: "60 stick"},
		{name: "only fuel that is kept", slot: sticks, in: 1, qty: 2,
			give: func(r *rig) { r.give(1, sticks, 5); r.give(2, idCoal, 1) }, keep: map[string]int{"stick": 5}, holds: "1 stick"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, f := smeltRig(t)
			f.stock(1, c.slot, c.in)
			r.give(0, idRawIron, c.qty)
			c.give(r)
			s, err := NewSmelt(w, r.self, furnacePos, "raw_iron", c.qty, Keep(c.keep))
			if err != nil {
				t.Fatal(err)
			}
			before := r.self().Inventory
			st, err := r.run(s, 12000)
			if st != Failed || err == nil || !strings.HasPrefix(err.Error(), "the furnace's fuel slot holds "+c.holds+", too few") {
				t.Fatalf("status %v, err %v", st, err)
			}
			if f.slots[0].count != 0 || f.slots[1].count != c.in {
				t.Errorf("furnace holds %d ingredient and %d fuel, want 0 and %d", f.slots[0].count, f.slots[1].count, c.in)
			}
			if after := r.self().Inventory; !reflect.DeepEqual(before, after) {
				t.Errorf("inventory changed from %v to %v", before, after)
			}
		})
	}
}

// An input that is also fuel is never burnt to make up a top up.
func TestSmeltDoesNotTopUpFuelWithItsOwnInput(t *testing.T) {
	s := &Smelt{input: "oak_log"}
	snap := belief.Snapshot{Inventory: []belief.Item{{Name: "oak_log", Count: 64}}}
	if n, err := s.topUp(snap, "oak_log", 1, 8); err == nil {
		t.Errorf("topUp = %d, want a refusal", n)
	}
}

// The fire takes a fuel item the moment the first ingredient lands, so a slot
// that held just enough looks one short from then on.
func TestSmeltDoesNotTopUpAFurnaceItAlreadyLit(t *testing.T) {
	r, w, f := smeltRig(t)
	f.stock(1, idCoal, 2)
	r.give(0, idRawIron, 8)
	r.give(1, idRawIron, 8)
	r.give(2, idOakPlanks, 2)
	s := newSmelt(t, w, r, "raw_iron", 16, nil)
	interruptWhen(t, r, s, func() bool { return r.have("raw_iron") == 8 && w[furnacePos] == "lit_furnace" }, 20)
	st, err := r.run(s, 12000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("iron_ingot") != 16 || r.have("oak_planks") != 2 {
		t.Errorf("ingots = %d, planks = %d", r.have("iron_ingot"), r.have("oak_planks"))
	}
}

func TestSmeltInterruptedAtAnyTickStillLoadsWhatIsNeeded(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		slot      int32
		in        int
		fuel      int32
		fuelStack []int
		rawStacks []int
		qty       int
		fuelLeft  int
	}{
		{name: "split coal", fuel: idCoal, fuelStack: []int{1, 1}, rawStacks: []int{8, 8}, qty: 16},
		{name: "split planks", fuel: idOakPlanks, fuelStack: []int{4, 4, 4}, rawStacks: []int{3, 3, 2}, qty: 8, fuelLeft: 6},
		{name: "topping up coal", slot: idCoal, in: 1, fuel: idCoal, fuelStack: []int{1, 1, 1}, rawStacks: []int{12, 12}, qty: 24, fuelLeft: 1},
		{name: "topping up planks", slot: idOakPlanks, in: 2, fuel: idOakPlanks, fuelStack: []int{2, 2, 2}, rawStacks: []int{4, 4}, qty: 8, fuelLeft: 2},
		{name: "enough already", slot: idCoal, in: 2, fuel: idCoal, fuelStack: []int{1}, rawStacks: []int{8, 8}, qty: 16, fuelLeft: 1},
	} {
		for _, idle := range []int{0, 1, 3 * cookTicks} {
			// Each sweep builds its own rigs, so they can share the cores.
			t.Run(fmt.Sprintf("%s idle %d", c.name, idle), func(t *testing.T) {
				t.Parallel()
				for k := 1; k < 70; k++ {
					r, w, f := smeltRig(t)
					if c.in > 0 {
						f.stock(1, c.slot, c.in)
					}
					slot := 0
					for _, n := range c.rawStacks {
						r.give(slot, idRawIron, n)
						slot++
					}
					for _, n := range c.fuelStack {
						r.give(slot, c.fuel, n)
						slot++
					}
					s := newSmelt(t, w, r, "raw_iron", c.qty, nil)
					st, err := Running, error(nil)
					for i := 0; i < k && st == Running; i++ {
						st, err = s.Step(t.Context(), r)
					}
					if st == Running {
						s.(Stopper).Stop(r)
						for range idle {
							if err := r.Tick(act.Input{}); err != nil {
								t.Fatal(err)
							}
						}
						s.(Resumer).Resume()
						st, err = r.run(s, 9000)
					}
					fuel := r.have("coal") + r.have("oak_planks")
					if st != Done || err != nil || r.have("iron_ingot") != c.qty || fuel != c.fuelLeft || f.slots[1].count != 0 {
						t.Fatalf("%s, stopped at tick %d for %d: %v %v, %d ingots, %d fuel carried, %d left in the slot",
							c.name, k, idle, st, err, r.have("iron_ingot"), fuel, f.slots[1].count)
					}
				}
			})
		}
	}
}

func TestSmeltLeavesAStandingFurnaceForStepToJudge(t *testing.T) {
	for _, c := range []struct {
		name string
		in   int
		raw  int
		fuel int
		want string
	}{
		{name: "fuel already in it", in: 2, raw: 8},
		{name: "no fuel anywhere", raw: 8, fuel: 0, want: "no fuel in inventory"},
		{name: "no ore anywhere", fuel: 1, want: "no raw_iron in inventory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, f := smeltRig(t)
			if c.in > 0 {
				f.stock(1, idCoal, c.in)
			}
			if c.raw > 0 {
				r.give(0, idRawIron, c.raw)
			}
			if c.fuel > 0 {
				r.give(1, idCoal, c.fuel)
			}
			s := newSmelt(t, w, r, "raw_iron", 8, nil)
			if err := s.Ready(r.self()); err != nil {
				t.Fatalf("Ready = %v", err)
			}
			st, err := r.run(s, 4000)
			if c.want == "" {
				if st != Done || err != nil {
					t.Fatalf("status %v, err %v", st, err)
				}
				return
			}
			if st != Failed || err == nil || err.Error() != c.want {
				t.Errorf("status %v, err %v, want %q", st, err, c.want)
			}
			if f.slots[0].count != 0 || f.slots[1].count != 0 || r.have("raw_iron") != c.raw || r.have("coal") != c.fuel {
				t.Errorf("furnace holds %d and %d, unit %d raw iron and %d coal",
					f.slots[0].count, f.slots[1].count, r.have("raw_iron"), r.have("coal"))
			}
		})
	}
}

func TestSmeltTakesItsOwnResultBeforeRefusing(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(f *furnaceSim)
		want string
	}{
		{"too little of the fuel in the slot", func(f *furnaceSim) { f.stock(1, idCoal, 1) },
			"the furnace's fuel slot holds 1 coal, too few for this smelt, and 1 more cannot be added"},
		{"no fuel", func(*furnaceSim) {}, "no fuel in inventory"},
		{"another ingredient", func(f *furnaceSim) { f.stock(0, idCobblestone, 1) }, "the furnace slot holds something else"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, f := smeltRig(t)
			f.stock(2, idIronIngot, 4)
			c.set(f)
			r.give(0, idRawIron, 16)
			if c.name != "no fuel" {
				r.give(1, idOakPlanks, 40)
			}
			st, err := r.run(newSmelt(t, w, r, "raw_iron", 16, nil), 4000)
			if st != Failed || err == nil || err.Error() != c.want {
				t.Errorf("status %v, err %v, want %q", st, err, c.want)
			}
			if r.have("iron_ingot") != 4 || f.slots[2].count != 0 || r.have("raw_iron") != 16 {
				t.Errorf("unit holds %d ingots and %d raw iron, %d left in the result slot",
					r.have("iron_ingot"), r.have("raw_iron"), f.slots[2].count)
			}
		})
	}
}

// What is left of a fire cannot be read from the window, so a furnace counted
// on can go out early.
func TestSmeltLightsTheFurnaceAgainWhenTheFireRunsOut(t *testing.T) {
	t.Parallel()
	const burn = 1600
	for _, c := range []struct {
		name string
		// in is the coal already in the furnace, and spare what the unit has
		// beyond its own.
		in     int
		carry  []int
		idle   int
		qty    int
		left   int
		relit  int
		refuse string
	}{
		{name: "nearly spent, someone else's coal", in: 1, carry: []int{4}, idle: burn - 100, qty: 8, left: 3, relit: 1},
		{name: "nearly spent, its own coal", carry: []int{5}, idle: burn - 100, qty: 8, left: 3, relit: 1},
		{name: "out while away, someone else's coal", in: 1, carry: []int{4}, idle: burn + 400, qty: 8, left: 3},
		{name: "out while away, its own coal", carry: []int{5}, idle: burn + 400, qty: 8, left: 3, relit: 1},
		{name: "nothing to light it with", in: 1, idle: burn - 100, qty: 8, relit: 0, refuse: "no fuel in inventory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, f := smeltRig(t)
			if c.in > 0 {
				f.stock(1, idCoal, c.in)
			}
			r.give(0, idRawIron, c.qty/2)
			r.give(1, idRawIron, c.qty/2)
			for i, n := range c.carry {
				r.give(2+i, idCoal, n)
			}
			log := &capture{}
			s := newSmelt(t, w, r, "raw_iron", c.qty, log)
			// Stop with half the ore in, and stay away while the fire burns.
			interruptWhen(t, r, s, func() bool { return f.slots[0].count > 0 && r.have("raw_iron") == c.qty/2 }, c.idle)
			st, err := r.run(s, 12000)
			if c.refuse != "" {
				if st != Failed || err == nil || err.Error() != c.refuse {
					t.Fatalf("status %v, err %v, want %q", st, err, c.refuse)
				}
				return
			}
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			if r.have("iron_ingot") != c.qty || r.have("coal") != c.left || len(events(log, "smelt_fire_out")) != c.relit {
				t.Errorf("ingots = %d, coal = %d (want %d), relit %d times (want %d)",
					r.have("iron_ingot"), r.have("coal"), c.left, len(events(log, "smelt_fire_out")), c.relit)
			}
		})
	}
}

// snuff takes the fuel out of the furnace and puts the fire out, as another
// player can.
func (f *furnaceSim) snuff() {
	f.slots[1], f.burn = slotStack{}, 0
	f.light()
}

// The server refuses a second move onto a slot the fire has just emptied, so a
// furnace with its ore already in takes one stack each time it is lit.
func TestSmeltLightsAFurnaceAgainOneStackAtATime(t *testing.T) {
	t.Parallel()
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 16)
	for slot := 1; slot <= 4; slot++ {
		r.give(slot, idCoal, 1)
	}
	log := &capture{}
	s := newSmelt(t, w, r, "raw_iron", 16, log)
	for i := 0; s.(*Smelt).phase != smCook; i++ {
		if i > 500 {
			t.Fatal("never started cooking")
		}
		s.Step(t.Context(), r)
	}
	f.snuff()
	st, err := r.run(s, 12000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("iron_ingot") != 16 || r.have("coal") != 0 || len(events(log, "smelt_fire_out")) != 2 {
		t.Errorf("ingots = %d, coal = %d, relit %d times", r.have("iron_ingot"), r.have("coal"), len(events(log, "smelt_fire_out")))
	}
}

func TestSmeltStopsLightingAFurnaceThatKeepsGoingOut(t *testing.T) {
	t.Parallel()
	r, w, f := smeltRig(t)
	r.give(0, idRawIron, 8)
	r.give(1, idCoal, 8)
	log := &capture{}
	s := newSmelt(t, w, r, "raw_iron", 8, log)
	tick := r.onTick
	r.onTick = func() {
		tick()
		if s.(*Smelt).phase == smCook {
			f.snuff()
		}
	}
	st, err := r.run(s, 30000)
	if st != Failed || err == nil || err.Error() != "the furnace made no iron_ingot" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := len(events(log, "smelt_fire_out")); got != collectRounds-1 || r.have("coal") != 8-collectRounds {
		t.Errorf("relit %d times, coal = %d", got, r.have("coal"))
	}
}

// A run that could go on after all must not fail for what stopped it before,
// and a furnace that is slow to start still has its fuel.
func TestSmeltResumedWithFuelInHandDropsItsRefusal(t *testing.T) {
	t.Parallel()
	r, w, f := smeltRig(t)
	f.stock(2, idIronIngot, 4)
	r.give(0, idRawIron, 12)
	log := &capture{}
	s := newSmelt(t, w, r, "raw_iron", 16, log)
	interruptWhen(t, r, s, func() bool { return s.(*Smelt).phase == smCollect }, 0)
	r.give(9, idCoal, 2)
	f.stall = true
	tick := r.onTick
	r.onTick = func() {
		f.stall = len(events(log, "smelt_wait")) == 0
		tick()
	}
	st, err := r.run(s, 12000)
	if st != Done || err != nil || r.have("iron_ingot") != 16 {
		t.Errorf("status %v, err %v, %d ingots", st, err, r.have("iron_ingot"))
	}
	if len(events(log, "smelt_wait")) != 1 || len(events(log, "smelt_fire_out")) != 0 {
		t.Errorf("waited %d times, lit again %d times", len(events(log, "smelt_wait")), len(events(log, "smelt_fire_out")))
	}
}
