package skill

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	idStick       = 500
	idWoodenAxe   = 502
	idTable       = 503
	stonePickUses = 131
	woodenUses    = 59
)

var upkeepIDs = map[string]int32{
	"cobblestone": idCobblestone, "oak_log": idOakLog, "oak_planks": idOakPlanks, "stick": idStick,
	"stone_pickaxe": idStonePick, "wooden_pickaxe": idWoodenPick, "wooden_axe": idWoodenAxe, "crafting_table": idTable,
}

func init() {
	for _, name := range []string{"stick", "wooden_axe", "crafting_table"} {
		itemTable = append(itemTable, protocol.ItemEntry{Name: "minecraft:" + name, RuntimeID: int16(upkeepIDs[name])})
	}
	extraBlocks["crafting_table"] = idTable
}

var toolUses = map[int32]int{idStonePick: stonePickUses, idWoodenPick: woodenUses, idWoodenAxe: woodenUses}

type recipe struct {
	in    map[string]int
	out   int
	table bool
}

var simRecipes = map[string]recipe{
	"oak_planks":     {in: map[string]int{"oak_log": 1}, out: 4},
	"stick":          {in: map[string]int{"oak_planks": 2}, out: 4},
	"crafting_table": {in: map[string]int{"oak_planks": 4}, out: 1},
	"stone_pickaxe":  {in: map[string]int{"cobblestone": 3, "stick": 2}, out: 1, table: true},
	"wooden_pickaxe": {in: map[string]int{"oak_planks": 3, "stick": 2}, out: 1, table: true},
	"wooden_axe":     {in: map[string]int{"oak_planks": 3, "stick": 2}, out: 1, table: true},
}

// shop is a rig whose server also crafts and wears tools out.
type shop struct {
	*rig
	table   protocol.BlockPos
	atTable bool
	damage  map[int32]int // by stack ID
	seen    int
	crafted []string
	log     capture
	// failCrafts is how many crafts the server refuses first.
	failCrafts int
	// grid is what a failed craft left in the crafting grid.
	grid, tableGrid []slotStack
	// stuck keeps the server from giving a grid's contents up.
	stuck   bool
	emptied int
	onEmpty func()
	// shut keeps a crafting table's window from opening.
	shut bool
	// mute keeps a slot change from being told yet.
	mute bool
}

func newShop(r *rig) *shop {
	s := &shop{rig: r, damage: map[int32]int{}}
	r.onTick = s.wear
	return s
}

func (s *shop) tool(slot int, item int32, uses int) {
	s.nextID++
	s.inv[slot] = slotStack{item, 1, s.nextID}
	s.damage[s.nextID] = toolUses[item] - uses
	s.tell(slot)
}

func (s *shop) tell(slot int) {
	if s.mute {
		return
	}
	in := instance(s.inv[slot])
	if d, ok := s.damage[s.inv[slot].id]; ok && s.inv[slot].count > 0 {
		in.Stack.NBTData = map[string]any{"Damage": int32(d)}
	}
	s.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: in})
}

// wear charges the held tool for a block the server just broke. Stone broken
// without a pickaxe drops nothing.
func (s *shop) wear() {
	for ; s.seen < s.breaks; s.seen++ {
		held := max(s.held, 0)
		it := &s.inv[held]
		limit, isTool := toolUses[it.item]
		if !isTool || it.count == 0 {
			if n := len(s.drops); n > 0 && s.drops[n-1].item == idCobblestone {
				s.drops = s.drops[:n-1]
			}
			continue
		}
		if s.damage[it.id]++; s.damage[it.id] >= limit {
			*it = slotStack{}
		}
		s.tell(held)
	}
}

func (s *shop) OpenChest(pos protocol.BlockPos, face int32, hotbar int, held belief.Item, hash uint32) error {
	if s.world[pos] == "crafting_table" {
		if !s.shut {
			s.atTable, s.table = true, pos
		}
		return nil
	}
	return s.rig.OpenChest(pos, face, hotbar, held, hash)
}

func (s *shop) Container() (bool, byte, protocol.BlockPos) {
	if s.atTable {
		return true, 99, s.table
	}
	return s.rig.Container()
}

func (s *shop) CloseContainer() error {
	if s.atTable {
		s.atTable = false
		return nil
	}
	return s.rig.CloseContainer()
}

func (s *shop) Craft(item string, times int) (int, error) {
	if s.failCrafts > 0 {
		s.failCrafts--
		return 0, act.ErrRejected
	}
	r, ok := simRecipes[item]
	if !ok {
		return 0, fmt.Errorf("no recipe for %s", item)
	}
	if r.table && !s.atTable {
		return 0, act.ErrNeedsTable
	}
	for name, n := range r.in {
		if s.have(name) < n*times {
			return 0, act.ErrMissingIngredients
		}
	}
	for name, n := range r.in {
		need := n * times
		for i := range s.inv {
			if need == 0 || s.inv[i].item != upkeepIDs[name] || s.inv[i].count == 0 {
				continue
			}
			take := min(need, s.inv[i].count)
			need -= take
			if s.inv[i].count -= take; s.inv[i].count == 0 {
				s.inv[i] = slotStack{}
			}
			s.tell(i)
		}
	}
	s.crafted = append(s.crafted, item)
	id := upkeepIDs[item]
	for i := range s.inv {
		if _, isTool := toolUses[id]; !isTool && s.inv[i].item == id && s.inv[i].count > 0 {
			s.inv[i].count += r.out * times
			s.tell(i)
			return r.out * times, nil
		}
	}
	for i := range s.inv {
		if s.inv[i].count == 0 {
			s.nextID++
			s.inv[i] = slotStack{id, r.out * times, s.nextID}
			s.tell(i)
			return r.out * times, nil
		}
	}
	return 0, fmt.Errorf("no room")
}

func (s *shop) stockChest(slot int, item int32, count int) {
	s.nextID++
	s.chest[slot] = slotStack{item, count, s.nextID}
}

// run steps the skill through the shop, so it sees the shop's craft and table,
// until it ends or until says stop.
func (s *shop) run(t *testing.T, sk Skill, maxTicks int, until func() bool) (Status, error) {
	t.Helper()
	for i := 0; i < maxTicks; i++ {
		before := s.ticks
		st, err := sk.Step(t.Context(), s)
		if st == Running && s.ticks == before {
			// What the runner does for a step that sent nothing.
			p := s.Pose()
			if err := s.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
				t.Fatal(err)
			}
		}
		if s.ticks-before > 1 {
			t.Fatalf("step %d sent %d inputs", i, s.ticks-before)
		}
		if st != Running || (until != nil && until()) {
			return st, err
		}
	}
	t.Fatalf("still running after %d ticks: %v", maxTicks, s.events())
	return Running, nil
}

func (s *shop) events() string {
	var b strings.Builder
	for _, l := range s.log.lines {
		if strings.HasPrefix(l.event, "tool_") {
			fmt.Fprintf(&b, "%s %v; ", l.event, l.fields)
		}
	}
	return b.String()
}

// toolWorld is the quarry with a deposit chest the unit can walk to.
func toolWorld() simWorld {
	w := quarry()
	w.fill("chest", 8, 1, 5, 8, 1, 5)
	return w
}

func (s *shop) miner(qty int) Skill {
	inner := NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", qty, 0)
	return NewToolUpkeep(s.world, s.self, chestPos, "pickaxe", inner, WithLogger(&s.log))
}

func TestUpkeepReplacesAPickaxeThatWearsOutMidTask(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idStonePick, 6)
	s.stockChest(26, idOakLog, 8)

	st, err := s.run(t, s.miner(16), 6000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if got := s.have("cobblestone"); got < 12 {
		t.Errorf("cobblestone = %d", got)
	}
	// Sixteen gathered on top of whatever the replacement spent.
	if s.breaks < 16 {
		t.Errorf("broke %d blocks", s.breaks)
	}
	if s.have("stone_pickaxe")+s.have("wooden_pickaxe") < 1 {
		t.Errorf("no new pickaxe; crafted %v: %s", s.crafted, s.events())
	}
	if s.world.count("crafting_table") != 1 {
		t.Errorf("crafting tables = %d", s.world.count("crafting_table"))
	}
}

func TestUpkeepTakesAReadyPickaxeFromTheChest(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.stockChest(3, idStonePick, 1)

	st, err := s.run(t, s.miner(4), 3000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if len(s.crafted) != 0 {
		t.Errorf("crafted %v with a pickaxe in the chest", s.crafted)
	}
}

func TestUpkeepWaitsWithoutMaterialsAndCarriesOnWhenGivenATool(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	up := s.miner(4)
	w := up.(Waiter)

	ticks := 0
	s.run(t, up, 4000, func() bool { ticks++; return ticks > 2*upkeepRecheckTicks+200 })
	reason, waiting := w.Waiting()
	if !waiting || !strings.HasPrefix(reason, "needs a tool") {
		t.Fatalf("waiting %v %q: %s", waiting, reason, s.events())
	}
	needed, failed := 0, 0
	for _, l := range s.log.lines {
		switch l.event {
		case "tool_needed":
			needed++
		case "tool_replace_failed":
			failed++
		}
	}
	if needed != 1 || failed != 1 {
		t.Errorf("said it %d and %d times, want once each: %s", needed, failed, s.events())
	}

	s.tool(1, idStonePick, stonePickUses)
	st, err := s.run(t, up, 3000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if _, waiting := w.Waiting(); waiting {
		t.Error("still waiting")
	}
}

func TestUpkeepTriesAgainAfterLosingAStackToAnotherUnit(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.stockChest(3, idStonePick, 1)
	s.takeStatus = []uint8{act.StatusBadSource}

	st, err := s.run(t, s.miner(4), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
}

func TestUpkeepFellsByHandUntilItCanMakeAnAxe(t *testing.T) {
	w := flatWorld(20)
	w.fill("oak_log", 9, 1, 9, 11, 2, 11)
	w.fill("chest", 8, 1, 5, 8, 1, 5)
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	inner := NewMineBlock(w, s.self, "oak_log", "oak_log", "axe", 8, 0)
	up := NewToolUpkeep(w, s.self, chestPos, "axe", inner, WithLogger(&s.log))
	if err := up.Ready(s.self()); err != nil {
		t.Fatal(err)
	}

	st, err := s.run(t, up, 6000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if s.have("wooden_axe") != 1 {
		t.Errorf("no axe; crafted %v: %s", s.crafted, s.events())
	}
	// The logs spent on the axe are gathered again.
	if got := s.have("oak_log"); got < 8 {
		t.Errorf("oak_log = %d, want 8", got)
	}
}

// Hold moves a stack up to the hotbar, stowing one first when it is full.
func (s *shop) Hold(item string, n int) error {
	id := upkeepIDs[item]
	from := -1
	held := 0
	for i := range s.inv {
		if s.inv[i].item != id || s.inv[i].count == 0 {
			continue
		}
		if i < hotbarSlots {
			held += s.inv[i].count
		} else if from < 0 {
			from = i
		}
	}
	if held >= n || from < 0 {
		return nil
	}
	to := -1
	for i := 0; i < hotbarSlots; i++ {
		if s.inv[i].count == 0 {
			to = i
			break
		}
	}
	if to < 0 {
		for i := hotbarSlots - 1; i >= 0; i-- {
			if s.inv[i].item != id {
				to = i
				break
			}
		}
		for i := hotbarSlots; i < len(s.inv); i++ {
			if s.inv[i].count == 0 {
				s.inv[i], s.inv[to] = s.inv[to], slotStack{}
				s.tell(i)
				s.tell(to)
				return act.ErrItemMoving
			}
		}
		return fmt.Errorf("no hotbar slot free")
	}
	s.inv[to], s.inv[from] = s.inv[from], slotStack{}
	s.tell(from)
	s.tell(to)
	return act.ErrItemMoving
}

func TestUpkeepBringsANewPickaxeUpToAFullHotbar(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idStonePick, 6)
	for i := 1; i < hotbarSlots; i++ {
		s.nextID++
		s.inv[i] = slotStack{idStick, 1, s.nextID}
		s.tell(i)
	}
	s.stockChest(26, idOakLog, 8)

	st, err := s.run(t, s.miner(16), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	made := 0
	for _, c := range s.crafted {
		if strings.HasSuffix(c, "_pickaxe") {
			made++
		}
	}
	if made != 1 {
		t.Errorf("made %d pickaxes, want 1: %s", made, s.events())
	}
}

func TestUpkeepDoesNotCountWhatItTakesFromTheChestAsGathered(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.stockChest(3, idCobblestone, 3)
	s.stockChest(26, idOakLog, 8)
	up := s.miner(8)
	p := up.(Progresser)

	most := 0
	st, err := s.run(t, up, 6000, func() bool {
		if s.breaks == 0 {
			most = max(most, p.Progress())
		}
		return false
	})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if most != 0 {
		t.Errorf("progress = %d before a block was broken", most)
	}
}

func TestAnAxeBreakingWithoutUpkeepLeavesTheUnitFellingByHand(t *testing.T) {
	w := flatWorld(20)
	w.fill("oak_log", 9, 1, 9, 11, 2, 11)
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	s.tool(0, idWoodenAxe, 2)

	st, err := s.run(t, NewMineBlock(w, s.self, "oak_log", "oak_log", "axe", 6, 0), 6000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// put places a stack in a slot; uses is the wear left when it is a tool.
func (s *shop) put(slot int, item int32, uses int) {
	if _, isTool := toolUses[item]; isTool {
		s.tool(slot, item, uses)
		return
	}
	s.nextID++
	s.inv[slot] = slotStack{item, uses, s.nextID}
	s.tell(slot)
}

func (s *shop) fillSlots(from, to int) {
	for i := from; i < to; i++ {
		s.put(i, idStick, 1)
	}
}

func TestUpkeepMovesACraftedPickaxeOffAFullHotbar(t *testing.T) {
	w := toolWorld()
	w.fill("crafting_table", 7, 1, 5, 7, 1, 5)
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	s.put(0, idStonePick, 6)
	// Nothing the recipe uses, so crafting frees no slot.
	for i := 1; i < hotbarSlots; i++ {
		s.put(i, idOakPlanks, 1)
	}
	s.put(20, idCobblestone, 3)
	s.put(21, idStick, 2)

	st, err := s.run(t, s.miner(16), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if len(s.crafted) != 1 {
		t.Errorf("crafted %v, want one pickaxe: %s", s.crafted, s.events())
	}
}

func TestUpkeepBringsUpAStowedPickaxeEvenAWornOne(t *testing.T) {
	for name, uses := range map[string]int{"good": stonePickUses, "worn": 9} {
		s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
		s.put(20, idStonePick, uses)

		st, err := s.run(t, s.miner(4), 4000, nil)
		if st != Done || err != nil {
			t.Errorf("%s: status %v, err %v: %s", name, st, err, s.events())
		}
	}
}

func TestUpkeepSaysSoWhenAPickaxeCannotReachTheHotbar(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.fillSlots(0, len(s.inv))
	s.put(20, idStonePick, stonePickUses)
	up := s.miner(4)

	ticks := 0
	s.run(t, up, 4000, func() bool { ticks++; return ticks > 300 })
	if reason, waiting := up.(Waiter).Waiting(); !waiting || !strings.HasPrefix(reason, "needs a tool") {
		t.Errorf("waiting %v %q: %s", waiting, reason, s.events())
	}
}

// lagged delays what the server says of a worn tool, as a slot update that
// arrives after the block has gone.
func (s *shop) lagged(ticks int) {
	var due []int
	s.onTick = func() {
		for len(due) > 0 && due[0] <= s.ticks {
			due = due[1:]
			s.tell(max(s.held, 0))
		}
		before := s.seen
		s.mute = true
		s.wear()
		s.mute = false
		if s.seen > before {
			due = append(due, s.ticks+ticks)
		}
	}
}

func TestUpkeepLetsAPickupFinishWhenThePickaxeGoesLate(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(0, idStonePick, 1)
	s.lagged(3)
	up := s.miner(4)

	ticks := 0
	st, err := s.run(t, up, 4000, func() bool { ticks++; return ticks > 600 })
	if st == Failed {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
}

func TestUpkeepCollectsTheLastBlockBeforeReplacing(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(0, idStonePick, 17)
	s.stockChest(3, idStonePick, 1)
	inner := NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", 8, 0)
	up := NewToolUpkeep(s.world, s.self, chestPos, "pickaxe", inner, WithLogger(&s.log))

	s.run(t, up, 4000, func() bool { return strings.Contains(s.events(), "tool_replacing") })
	if cut := len(inner.(Cutter).Cut()); s.breaks == 0 || cut != s.breaks {
		t.Errorf("recorded %d of %d blocks broken", cut, s.breaks)
	}
}

func TestUpkeepStopsWaitingOnceGivenAWornPickaxe(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	up := s.miner(4)
	w := up.(Waiter)
	s.run(t, up, 4000, func() bool { _, waiting := w.Waiting(); return waiting })

	s.put(0, idStonePick, 9)
	s.run(t, up, 2000, func() bool { return s.breaks > 0 })
	if reason, waiting := w.Waiting(); waiting {
		t.Errorf("digging while waiting: %q", reason)
	}
}

func TestUpkeepNeverReportsMoreThanWasDug(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(0, idStonePick, 15)
	s.stockChest(3, idCobblestone, 3)
	s.stockChest(26, idOakLog, 8)
	up := s.miner(8)

	over := 0
	st, err := s.run(t, up, 6000, func() bool {
		over = max(over, up.(Progresser).Progress()-s.breaks)
		return false
	})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if over > 0 {
		t.Errorf("reported %d more than was dug", over)
	}
}

func TestUpkeepDoesNotCryWantOverALostRace(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(9, idCobblestone, 3)
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	s.failCrafts = 1
	up := s.miner(4)

	said := ""
	st, err := s.run(t, up, 8000, func() bool {
		if reason, waiting := up.(Waiter).Waiting(); waiting {
			said = reason
		}
		return false
	})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if said != "" {
		t.Errorf("said %q with a pickaxe there to be had", said)
	}
}

func TestEachTryPutsTheTableSomewhereElse(t *testing.T) {
	w := toolWorld()
	first, ok := freeCellBeside(w, chestPos, 0)
	second, ok2 := freeCellBeside(w, chestPos, 1)
	if !ok || !ok2 || first == second {
		t.Errorf("cells %v and %v", first, second)
	}
}

func TestUpkeepBacksOffAcrossTasks(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(9, idCobblestone, 3)
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	s.failCrafts = 100
	memory := NewUpkeepMemory()
	task := func() Skill {
		inner := s.miner(4).(*ToolUpkeep).inner
		return NewToolUpkeep(s.world, s.self, chestPos, "pickaxe", inner, WithLogger(&s.log), WithUpkeepMemory(memory))
	}

	s.run(t, task(), 4*upkeepRetryTicks, func() bool { return s.failCrafts == 100-upkeepTries })
	if s.failCrafts != 100-upkeepTries {
		t.Fatalf("tried %d crafts, want %d: %s", 100-s.failCrafts, upkeepTries, s.events())
	}
	// The next tasks wait the long rest out rather than start over.
	for range 3 {
		until := s.ticks + 2*upkeepRetryTicks
		s.run(t, task(), 4*upkeepRetryTicks, func() bool { return s.ticks >= until })
	}
	if got := 100 - s.failCrafts; got != upkeepTries {
		t.Errorf("tried %d crafts, want no more than %d before the rest is over", got, upkeepTries)
	}
}

func TestUpkeepRetriesAtOnceAfterAGoodTool(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(9, idCobblestone, 3)
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	s.failCrafts = upkeepTries
	up := s.miner(4).(*ToolUpkeep)
	s.run(t, up, 4*upkeepRetryTicks, func() bool { return s.failCrafts == 0 && up.chain == nil })

	s.tool(0, idStonePick, 100)
	until := s.ticks + 3
	s.run(t, up, upkeepRetryTicks, func() bool { return s.ticks >= until })
	s.inv[0] = slotStack{}
	s.tell(0)
	s.failCrafts = 1
	until = s.ticks + upkeepRetryTicks/2
	s.run(t, up, upkeepRetryTicks, func() bool { return s.failCrafts == 0 || s.ticks >= until })
	if s.failCrafts != 0 {
		t.Errorf("no retry after a good tool came and went: %s", s.events())
	}
}

func TestUpkeepMemoryTakesTasksBuiltAtOnce(t *testing.T) {
	memory := NewUpkeepMemory()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			memory.backoff("pickaxe")
			memory.backoff("axe")
		})
	}
	wg.Wait()
}

func (s *shop) GridHeld() (own, table bool) { return len(s.grid) > 0, len(s.tableGrid) > 0 }

// EmptyGrid returns what the one grid within reach holds, as the server does:
// the table's while its window is open, else the unit's own.
func (s *shop) EmptyGrid() {
	s.emptied++
	if s.onEmpty != nil {
		s.onEmpty()
	}
	held := &s.grid
	if s.atTable {
		held = &s.tableGrid
	}
	if s.stuck {
		return
	}
	for _, st := range *held {
		for i := range s.inv {
			if s.inv[i].count == 0 {
				s.inv[i] = st
				s.tell(i)
				break
			}
		}
	}
	*held = nil
}

// onlyCobbleInGrid is a unit whose one source of a pickaxe head is the three
// cobblestone a failed craft left in a grid.
func onlyCobbleInGrid(t *testing.T, w simWorld, table bool) *shop {
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	s.nextID++
	left := []slotStack{{idCobblestone, 3, s.nextID}}
	if table {
		s.tableGrid = left
	} else {
		s.grid = left
	}
	return s
}

func TestUpkeepEmptiesAGridBeforeItPlans(t *testing.T) {
	for _, tc := range []struct {
		name  string
		table bool
	}{{"the unit's own", false}, {"the crafting table's", true}} {
		t.Run(tc.name, func(t *testing.T) {
			w := toolWorld()
			if tc.table {
				cell, ok := freeCellBeside(w, chestPos, 0)
				if !ok {
					t.Fatal("no cell for a table")
				}
				w[cell] = "crafting_table"
			}
			s := onlyCobbleInGrid(t, w, tc.table)
			up := s.miner(2).(*ToolUpkeep)
			// The inner skill is stopped before the unit turns to the grid.
			s.onEmpty = func() {
				if up.chain == nil {
					t.Error("emptied the grid while the inner skill still ran")
				}
			}

			st, err := s.run(t, up, 2000, func() bool { return len(s.crafted) > 0 })
			if len(s.crafted) == 0 || s.crafted[0] != "stone_pickaxe" {
				t.Fatalf("crafted %v (status %v, err %v): %s", s.crafted, st, err, s.events())
			}
		})
	}
}

func TestUpkeepSpacesOutTriesAtAStuckGrid(t *testing.T) {
	s := onlyCobbleInGrid(t, toolWorld(), false)
	s.stuck = true
	up := s.miner(2)

	until := s.ticks + 5*upkeepRetryTicks/2
	s.run(t, up, 4*upkeepRetryTicks, func() bool { return s.ticks >= until })
	if s.emptied < 2 || s.emptied > 3 {
		t.Errorf("tried %d times over two and a half retry waits, want one each wait", s.emptied)
	}
}

func TestUpkeepGoesToItsChestWhenTheTableCannotBeOpened(t *testing.T) {
	w := toolWorld()
	cell, ok := freeCellBeside(w, chestPos, 0)
	if !ok {
		t.Fatal("no cell for a table")
	}
	w[cell] = "crafting_table"
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	s.shut = true
	s.nextID++
	s.tableGrid = []slotStack{{idCobblestone, 3, s.nextID}}
	up := s.miner(2).(*ToolUpkeep)
	s.run(t, up, 6000, func() bool { return up.fails >= upkeepTries && up.chain == nil })

	// Someone leaves a pickaxe once the failures have piled up.
	s.stockChest(3, idStonePick, 1)
	st, err := s.run(t, up, 4*upkeepRecheckTicks, func() bool { return s.have("stone_pickaxe") > 0 })
	if s.have("stone_pickaxe") == 0 {
		t.Fatalf("never fetched the pickaxe in its chest (status %v, err %v): %s", st, err, s.events())
	}
}

func TestUpkeepEmptiesTheGridOfATableKnownFarFromTheChest(t *testing.T) {
	w := toolWorld()
	at := protocol.BlockPos{chestPos.X() + tableSearch + 3, chestPos.Y(), chestPos.Z()}
	w[at] = "crafting_table"
	s := onlyCobbleInGrid(t, w, true)
	up := s.miner(2).(*ToolUpkeep)
	up.table = &at

	st, err := s.run(t, up, 4000, func() bool { return len(s.crafted) > 0 })
	if len(s.crafted) == 0 || s.crafted[0] != "stone_pickaxe" {
		t.Fatalf("crafted %v (status %v, err %v): %s", s.crafted, st, err, s.events())
	}
}

func TestUpkeepDoesNotTakeWhatTheGridGaveBackAsBrought(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idStonePick, 100)
	up := s.miner(20).(*ToolUpkeep)
	mine := up.inner.(*Mine)
	s.run(t, up, 400, func() bool { return mine.started })

	s.inv[0] = slotStack{}
	s.tell(0)
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	s.nextID++
	s.grid = []slotStack{{idCobblestone, 5, s.nextID}}
	before := mine.baseline

	s.run(t, up, 2000, func() bool { return len(s.crafted) > 0 && up.chain == nil })
	if len(s.crafted) == 0 {
		t.Fatalf("made nothing: %s", s.events())
	}
	// Two cobblestone came back beyond the three the head spent.
	if mine.baseline != before {
		t.Errorf("baseline rose from %d to %d over what was already the unit's", before, mine.baseline)
	}
}
