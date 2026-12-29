package skill

import (
	"fmt"
	"slices"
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
	// late has the table list its grid only after its window is seen open,
	// as the server does: until then there is nothing to take.
	late, unlisted, sawOpen bool
}

func (s *shop) Tick(in act.Input) error {
	if s.sawOpen {
		s.unlisted, s.sawOpen = false, false
	}
	return s.rig.Tick(in)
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
			s.unlisted = s.late
		}
		return nil
	}
	return s.rig.OpenChest(pos, face, hotbar, held, hash)
}

func (s *shop) Container() (bool, byte, protocol.BlockPos) {
	if s.atTable {
		s.sawOpen = true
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	if s.stuck || s.atTable && s.unlisted {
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

const (
	idShield = 9001 + iota
	idArrow
	idTotem
)

// The wear of a stone pickaxe with a twentieth of its blocks left.
const nearlySpent = stonePickUses - 6

func init() {
	for id, name := range map[int16]string{idShield: "shield", idArrow: "arrow",
		idTotem: "totem_of_undying"} {
		itemTable = append(itemTable, protocol.ItemEntry{Name: "minecraft:" + name, RuntimeID: id})
	}
}

type stowed struct {
	slot, count int
	item        int32
	damage      int
}

// dive is a shaft with an ore beside its stair, on a unit that keeps itself in
// pickaxes and works its own inventory moves.
type dive struct {
	*rig
	world simWorld
	ore   protocol.BlockPos
	log   *capture
	sk    Skill
	moves int
}

func newDive(t *testing.T, block string, ores []OreKind, held []stowed) *dive {
	t.Helper()
	d := &dive{world: mineWorld(), ore: protocol.BlockPos{12, -1, 11}, log: &capture{}}
	d.world[d.ore] = block
	d.rig = newRig(t, d.world, feetAt(3, 1, 3))
	for _, h := range held {
		d.nextID++
		d.inv[h.slot] = slotStack{h.item, max(h.count, 1), d.nextID}
		in := instance(d.inv[h.slot])
		if h.damage > 0 {
			in.Stack.NBTData = map[string]any{"Damage": int32(h.damage)}
		}
		d.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(h.slot), NewItem: in})
	}
	d.onWrite = func(pk packet.Packet) bool {
		if req, ok := pk.(*packet.ItemStackRequest); ok {
			for _, q := range req.Requests {
				p, place := q.Actions[0].(*protocol.PlaceStackRequestAction)
				if place && p.Source.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory &&
					p.Destination.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory {
					d.moves++
				}
			}
		}
		return false
	}
	d.sk = NewToolUpkeep(d.world, d.self, chestPos, "pickaxe", newShaft(t, d.world, d.rig, oreSpec(4, ores...), d.log), WithLogger(d.log))
	return d
}

func (d *dive) finish(t *testing.T) {
	t.Helper()
	if st, err := d.run(d.sk, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func (d *dive) onHotbar(name string) bool {
	for _, it := range d.self().Inventory {
		if it.Slot < hotbarSlots && it.Name == name {
			return true
		}
	}
	return false
}

func TestUpkeepBringsUpTheBetterPickaxe(t *testing.T) {
	wooden, stone := stowed{slot: 0, item: idWoodenPick}, stowed{slot: 20, item: idStonePick}
	spentStone := stowed{slot: 0, item: idStonePick, damage: nearlySpent}
	for _, c := range []struct {
		name  string
		ore   string
		ores  []OreKind
		held  []stowed
		moves int
		bar   string
		left  bool
	}{
		{name: "the ore needs it", ore: "iron_ore", ores: []OreKind{OreIron}, held: []stowed{wooden, stone},
			moves: 1, bar: "stone_pickaxe"},
		{name: "the one in hand will do", ore: "coal_ore", ores: []OreKind{OreCoal}, held: []stowed{wooden, stone},
			bar: "wooden_pickaxe"},
		{name: "it takes some of the ores", ore: "iron_ore", ores: []OreKind{OreIron, OreDiamond},
			held: []stowed{wooden, stone}, moves: 1, bar: "stone_pickaxe"},
		{name: "it is nearly spent", ore: "iron_ore", ores: []OreKind{OreIron},
			held: []stowed{wooden, {slot: 20, item: idStonePick, damage: nearlySpent}}, bar: "wooden_pickaxe", left: true},
		{name: "a spent one that does the work is used up first", ore: "iron_ore", ores: []OreKind{OreIron},
			held: []stowed{spentStone, {slot: 1, item: idWoodenPick}, stone}, bar: "stone_pickaxe"},
		{name: "a spent one in hand is replaced by a lesser", ore: "iron_ore", ores: []OreKind{OreIron},
			held: []stowed{spentStone, {slot: 20, item: idWoodenPick}}, moves: 1, bar: "wooden_pickaxe"},
		{name: "a spent one in hand is replaced by its like", ore: "iron_ore", ores: []OreKind{OreIron},
			held: []stowed{spentStone, stone}, moves: 1, bar: "stone_pickaxe"},
		{name: "the one that does the work, not the last seen", ore: "iron_ore", ores: []OreKind{OreIron},
			held: []stowed{{slot: 10, item: idStonePick}, {slot: 20, item: idWoodenPick}}, moves: 1, bar: "stone_pickaxe"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDive(t, c.ore, c.ores, c.held)
			d.finish(t)
			if got := d.world[d.ore] == c.ore; got != c.left {
				t.Errorf("%s left in the wall = %v, want %v", c.ore, got, c.left)
			}
			if d.moves != c.moves || !d.onHotbar(c.bar) {
				t.Errorf("moves = %d, want %d with a %s on the hotbar: %v", d.moves, c.moves, c.bar, d.self().Inventory)
			}
		})
	}
}

// fullHotbar is a hotbar of single harmless items, with the slots given put in
// their place.
func fullHotbar(put ...stowed) []stowed {
	bar := make([]stowed, hotbarSlots)
	for i := range bar {
		bar[i] = stowed{slot: i, item: idStick}
	}
	bar[0] = stowed{slot: 0, item: idWoodenPick}
	for _, p := range put {
		bar[p.slot] = p
	}
	return bar
}

// Once the better pickaxe wears out the lesser one comes back, and stays: the
// worn one is not brought up again for its tier.
func TestUpkeepDoesNotSwapPickaxesBackAndForth(t *testing.T) {
	held := append(fullHotbar(stowed{slot: 0, item: idStick}, stowed{slot: 8, item: idWoodenPick}),
		stowed{slot: 20, item: idStonePick})
	d := newDive(t, "iron_ore", []OreKind{OreIron}, held)
	// The simulated server forgets a stack's wear when it moves it, so the wear
	// is put back wherever the stone one lands.
	worn, at := false, -1
	d.onTick = func() {
		for slot, s := range d.inv {
			if s.item != idStonePick || slot == at || !worn && slot != 8 {
				continue
			}
			worn, at = true, slot
			in := instance(s)
			in.Stack.NBTData = map[string]any{"Damage": int32(nearlySpent)}
			d.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: in})
		}
	}
	d.finish(t)
	// Two swaps, each a stow and a move up.
	if !worn || d.moves != 4 || !d.onHotbar("wooden_pickaxe") || d.onHotbar("stone_pickaxe") {
		t.Errorf("worn = %v, moves = %d: %v", worn, d.moves, d.self().Inventory)
	}
}

func TestUpkeepPutsOnlyAPickaxeAwayToUpgrade(t *testing.T) {
	last := hotbarSlots - 1
	for _, c := range []struct {
		name string
		put  []stowed
		kept string
	}{
		{"a building block", []stowed{{slot: 5, item: idDirt, count: 9}}, "dirt"},
		{"food", []stowed{{slot: 5, item: 340, count: 5}}, "bread"},
		{"a single oddment", []stowed{{slot: last, item: idStick}}, "stick"},
		{"arrows", []stowed{{slot: 4, item: idArrow, count: 16}}, "arrow"},
		{"a totem", []stowed{{slot: last, item: idTotem}}, "totem_of_undying"},
		{"a water bucket", []stowed{{slot: last, item: extraBlocks["water_bucket"]}}, "water_bucket"},
		{"a shield", []stowed{{slot: last, item: idShield}}, "shield"},
		{"a sword", []stowed{{slot: last, item: 343}}, "stone_sword"},
		{"a stack goes before the pickaxe", []stowed{{slot: 0, item: idStick}, {slot: 2, item: idDirt, count: 9},
			{slot: last, item: idWoodenPick}}, "dirt"},
		{"the worse pickaxe", []stowed{{slot: 0, item: idStick}, {slot: last, item: idWoodenPick}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDive(t, "iron_ore", []OreKind{OreIron},
				append(fullHotbar(c.put...), stowed{slot: 20, item: idStonePick}))
			d.finish(t)
			move := c.kept == ""
			if got := d.onHotbar("stone_pickaxe"); got != move || (d.moves > 0) != move {
				t.Errorf("stone pickaxe on the hotbar = %v after %d moves, want %v", got, d.moves, move)
			}
			blocked := events(d.log, "tool_upgrade_blocked")
			if move && len(blocked) != 0 || !move && (!d.onHotbar(c.kept) || len(blocked) != 1 || blocked[0]["kept"] != c.kept) {
				t.Errorf("tool_upgrade_blocked = %v", blocked)
			}
		})
	}
}

// Replacing a spent tool, or bringing up the only one, is not held back by
// what makes way for it.
func TestUpkeepReplacesASpentToolWhateverMakesWay(t *testing.T) {
	worn := 5
	for _, c := range []struct {
		kind, inHand, stored string
	}{
		{"pickaxe", "stone_pickaxe", "stone_pickaxe"},
		{"pickaxe", "", "stone_pickaxe"},
		{"axe", "wooden_axe", "stone_axe"},
	} {
		inv := []belief.Item{{Slot: 0, Name: "bread", Count: 5}}
		for slot := 1; slot < hotbarSlots-1; slot++ {
			inv = append(inv, belief.Item{Slot: slot, Name: "stick", Count: 1})
		}
		last := belief.Item{Slot: 8, Name: "stick", Count: 1}
		if c.inHand != "" {
			last.Name, last.DurabilityPct = c.inHand, &worn
		}
		inv = append(inv, last, belief.Item{Slot: 20, Name: c.stored, Count: 1})
		inner := NewMineBlock(simWorld{}, nil, "stone", "cobblestone", c.kind, 1, 0)
		up := NewToolUpkeep(simWorld{}, nil, chestPos, c.kind, inner).(*ToolUpkeep)
		if name, _, ok := up.stowed(belief.Snapshot{Inventory: inv}); !ok || name != c.stored {
			t.Errorf("%s with %q in hand: stowed = %q, %v", c.kind, c.inHand, name, ok)
		}
	}
}

// The actuator moves the least damaged stored copy, so a spent one stored ahead
// of a sound one does not hold that one back.
func TestUpkeepBringsUpTheSoundCopyForItsTier(t *testing.T) {
	last := hotbarSlots - 1
	spent := stowed{slot: 9, item: idStonePick, damage: nearlySpent}
	sound := stowed{slot: 20, item: idStonePick}
	full := fullHotbar(stowed{slot: 0, item: idStick}, stowed{slot: last - 1, item: 340},
		stowed{slot: last, item: idWoodenPick})
	for _, c := range []struct {
		name  string
		held  []stowed
		moves int
		bar   string
		food  bool
	}{
		{name: "full hotbar", held: append(slices.Clone(full), spent, sound), moves: 2, bar: "stone_pickaxe", food: true},
		{name: "free hotbar slot", held: []stowed{{slot: 0, item: idWoodenPick}, spent, sound}, moves: 1, bar: "stone_pickaxe"},
		{name: "the sound one is ahead", held: append(slices.Clone(full), stowed{slot: 9, item: idStonePick},
			stowed{slot: 20, item: idStonePick, damage: nearlySpent}), moves: 2, bar: "stone_pickaxe", food: true},
		{name: "another item does the same work", held: append(slices.Clone(full), stowed{slot: 9, item: idStonePick, damage: nearlySpent},
			stowed{slot: 10, item: idIronPick}, stowed{slot: 20, item: idStonePick, damage: nearlySpent}), moves: 2, bar: "iron_pickaxe", food: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDive(t, "iron_ore", []OreKind{OreIron}, c.held)
			d.finish(t)
			if d.moves != c.moves || !d.onHotbar(c.bar) || c.food && !d.onHotbar("bread") {
				t.Errorf("moves = %d, want %d with a %s on the hotbar: %v", d.moves, c.moves, c.bar, d.self().Inventory)
			}
		})
	}
}

// Replacing a tool takes one the actuator will move sound where there is one,
// and of two that do the same the last stored, as before.
func TestUpkeepChoosesAmongStoredTools(t *testing.T) {
	spent := 5
	for _, c := range []struct {
		name   string
		stored []belief.Item
		want   string
	}{
		{"the last of two that do the same", []belief.Item{
			{Slot: 10, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "iron_pickaxe", Count: 1}}, "iron_pickaxe"},
		{"the other order", []belief.Item{
			{Slot: 10, Name: "iron_pickaxe", Count: 1}, {Slot: 20, Name: "stone_pickaxe", Count: 1}}, "stone_pickaxe"},
		{"the better one, though a spent copy of it is ahead", []belief.Item{
			{Slot: 10, Name: "stone_pickaxe", Count: 1, DurabilityPct: &spent},
			{Slot: 11, Name: "wooden_pickaxe", Count: 1}, {Slot: 20, Name: "stone_pickaxe", Count: 1}}, "stone_pickaxe"},
		{"of two that do the same, the one that moves sound", []belief.Item{
			{Slot: 10, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent},
			{Slot: 11, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent}}, "stone_pickaxe"},
		{"a spent copy in hand is not the one that would move", []belief.Item{
			{Slot: 0, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent},
			{Slot: 10, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "iron_pickaxe", Count: 1}}, "iron_pickaxe"},
		{"a spent one is not traded for a spent one", []belief.Item{
			{Slot: 0, Name: "stone_pickaxe", Count: 1, DurabilityPct: &spent},
			{Slot: 20, Name: "stone_pickaxe", Count: 1, DurabilityPct: &spent}}, ""},
		{"the last of two that would upgrade", []belief.Item{{Slot: 0, Name: "wooden_pickaxe", Count: 1},
			{Slot: 10, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "iron_pickaxe", Count: 1}}, "iron_pickaxe"},
		{"the other order to upgrade", []belief.Item{{Slot: 0, Name: "wooden_pickaxe", Count: 1},
			{Slot: 10, Name: "iron_pickaxe", Count: 1}, {Slot: 20, Name: "stone_pickaxe", Count: 1}}, "stone_pickaxe"},
		{"the better to upgrade, not the last stored", []belief.Item{{Slot: 0, Name: "wooden_pickaxe", Count: 1},
			{Slot: 10, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "wooden_pickaxe", Count: 1}}, "stone_pickaxe"},
		{"listed out of slot order", []belief.Item{
			{Slot: 11, Name: "stone_pickaxe", Count: 1}, {Slot: 20, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent},
			{Slot: 10, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent}}, "stone_pickaxe"},
	} {
		inner := NewMineBlockWith(simWorld{}, nil, "iron_ore", "raw_iron", "pickaxe", 1, 0, NeedTier(1))
		up := NewToolUpkeep(simWorld{}, nil, chestPos, "pickaxe", inner).(*ToolUpkeep)
		if name, _, _ := up.stowed(belief.Snapshot{Inventory: c.stored}); name != c.want {
			t.Errorf("%s: stowed = %q, want %q", c.name, name, c.want)
		}
	}
}

// With nothing usable in hand the better one is owed even where its spent copy
// moves first: it still digs.
func TestUpkeepReplacesByTierBeforeWear(t *testing.T) {
	d := newDive(t, "iron_ore", []OreKind{OreIron}, []stowed{
		{slot: 9, item: idStonePick, damage: nearlySpent}, {slot: 10, item: idWoodenPick}, {slot: 20, item: idStonePick}})
	d.finish(t)
	if d.world[d.ore] == "iron_ore" || !d.onHotbar("stone_pickaxe") {
		t.Errorf("iron left or no stone pickaxe up: %v", d.self().Inventory)
	}
}

// A replacement is the last sound one stored, as before tiers were looked at,
// unless another does more for the work or, doing as much, comes up sound.
func TestUpkeepReplacesAsBeforeUnlessAnotherIsBetter(t *testing.T) {
	spent := 5
	type tool struct {
		name  string
		tier  int
		spent bool
	}
	var tools []tool
	for tier, name := range []string{"wooden_pickaxe", "stone_pickaxe", "iron_pickaxe"} {
		tools = append(tools, tool{name, tier, false}, tool{name, tier, true})
	}
	layouts := [][]tool{nil}
	for from := 0; len(layouts[from]) < 3; from++ {
		for _, next := range tools {
			layouts = append(layouts, append(slices.Clone(layouts[from]), next))
		}
	}
	for need := range 3 {
		inner := NewMineBlockWith(simWorld{}, nil, "iron_ore", "raw_iron", "pickaxe", 1, 0, NeedTier(need))
		for _, hand := range []string{"", "wooden_pickaxe", "stone_pickaxe", "iron_pickaxe"} {
			for _, stored := range layouts {
				var inv []belief.Item
				if hand != "" {
					inv = append(inv, belief.Item{Slot: 0, Name: hand, Count: 1, DurabilityPct: &spent})
				}
				last, worn := "", ""
				first := map[string]tool{}
				for i, it := range stored {
					item := belief.Item{Slot: hotbarSlots + i, Name: it.name, Count: 1}
					if it.spent {
						item.DurabilityPct, worn = &spent, it.name
					} else {
						last = it.name
					}
					// The copy that would move is a sound one where there is one.
					if f, seen := first[it.name]; !seen || f.spent && !it.spent {
						first[it.name] = it
					}
					inv = append(inv, item)
				}
				before := last
				if before == "" && hand == "" {
					before = worn
				}
				beats := func(a, b tool) bool {
					x, y := min(a.tier, need), min(b.tier, need)
					return x > y || x == y && !first[a.name].spent && first[b.name].spent
				}
				best := func(name string) bool {
					i := slices.IndexFunc(stored, func(it tool) bool { return it.name == name && !it.spent })
					return i >= 0 && !slices.ContainsFunc(stored, func(it tool) bool { return !it.spent && beats(it, stored[i]) })
				}
				up := NewToolUpkeep(simWorld{}, nil, chestPos, "pickaxe", inner).(*ToolUpkeep)
				name, _, ok := up.stowed(belief.Snapshot{Inventory: inv})
				same := name == before
				if ok != (before != "") || last == "" && !same || best(last) && !same || last != "" && !best(name) {
					t.Fatalf("need %d, %q in hand, stored %v: stowed = %q, before %q", need, hand, stored, name, before)
				}
			}
		}
	}
}

func TestUpkeepUpgradesWithALesserOneThatMovesSound(t *testing.T) {
	spent := 5
	inner := NewMineBlockWith(simWorld{}, nil, "diamond_ore", "diamond", "pickaxe", 1, 0, NeedTier(2))
	up := NewToolUpkeep(simWorld{}, nil, chestPos, "pickaxe", inner).(*ToolUpkeep)
	name, _, _ := up.stowed(belief.Snapshot{Inventory: []belief.Item{
		{Slot: 0, Name: "wooden_pickaxe", Count: 1},
		{Slot: 10, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent},
		{Slot: 11, Name: "stone_pickaxe", Count: 1},
		{Slot: 20, Name: "iron_pickaxe", Count: 1, DurabilityPct: &spent},
	}})
	if name != "stone_pickaxe" {
		t.Errorf("stowed = %q, want the stone one", name)
	}
}

func TestUpkeepTakesTheTierFromTheWork(t *testing.T) {
	iron := func() Skill {
		return NewMineBlockWith(simWorld{}, nil, "iron_ore", "raw_iron", "pickaxe", 1, 0, NeedTier(1))
	}
	for _, c := range []struct {
		name  string
		kind  string
		inner Skill
		want  string
	}{
		{"mining ore that needs it", "pickaxe", iron(), "stone_pickaxe"},
		{"mining what anything breaks", "pickaxe",
			NewMineBlock(simWorld{}, nil, "stone", "cobblestone", "pickaxe", 1, 0), ""},
		{"felling with a tier asked", "pickaxe",
			NewFell(simWorld{}, nil, "oak_log", "oak_log", "pickaxe", 1, 0, []MineOption{NeedTier(1)}), "stone_pickaxe"},
		{"an axe has no tiers", "axe", NewMineBlock(simWorld{}, nil, "oak_log", "oak_log", "axe", 1, 0), ""},
	} {
		up := NewToolUpkeep(simWorld{}, nil, chestPos, c.kind, c.inner).(*ToolUpkeep)
		name, _, _ := up.stowed(belief.Snapshot{Inventory: []belief.Item{
			{Slot: 0, Name: "wooden_" + c.kind, Count: 1}, {Slot: 20, Name: "stone_" + c.kind, Count: 1}}})
		if name != c.want {
			t.Errorf("%s: stowed = %q, want %q", c.name, name, c.want)
		}
	}
}

func TestUpkeepDoesNotTryAMoveWithNowhereToPutThings(t *testing.T) {
	last := hotbarSlots - 1
	held := append(fullHotbar(stowed{slot: 0, item: idStick}, stowed{slot: last, item: idWoodenPick}),
		stowed{slot: 20, item: idStonePick})
	for slot := hotbarSlots; slot < inventorySlots; slot++ {
		if slot != 20 {
			held = append(held, stowed{slot: slot, item: idStick})
		}
	}
	d := newDive(t, "iron_ore", []OreKind{OreIron}, held)
	d.finish(t)
	if d.moves != 0 || len(events(d.log, "tool_replace_failed")) != 0 {
		t.Errorf("moves = %d, failures %v", d.moves, events(d.log, "tool_replace_failed"))
	}
	if got := events(d.log, "tool_upgrade_blocked"); len(got) != 1 || got[0]["kept"] != "a full inventory" {
		t.Errorf("tool_upgrade_blocked = %v", got)
	}
}

func TestUpkeepDigsOnWhenTheBetterPickaxeBreaks(t *testing.T) {
	d := newDive(t, "iron_ore", []OreKind{OreIron},
		[]stowed{{slot: 0, item: idWoodenPick}, {slot: 20, item: idStonePick}})
	broke := false
	d.onTick = func() {
		if broke || d.world[d.ore] == "iron_ore" {
			return
		}
		for slot, s := range d.inv {
			if s.item == idStonePick {
				broke, d.inv[slot] = true, slotStack{}
				d.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: instance(d.inv[slot])})
			}
		}
	}
	d.finish(t)
	if !broke || d.moves != 1 || !d.onHotbar("wooden_pickaxe") {
		t.Errorf("broke = %v, moves = %d: %v", broke, d.moves, d.self().Inventory)
	}
}
