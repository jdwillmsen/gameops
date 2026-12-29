package skill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
)

// Waiter is implemented by skills that can be held up by something the unit
// cannot change itself. The task stays running meanwhile, so it can still be
// cancelled or interrupted, but the wait is reported and does not count toward
// its timeout while no other task is queued behind it.
type Waiter interface {
	Waiting() (reason string, waiting bool)
}

const (
	// A tool with this share of its wear left or less is replaced while it can
	// still dig: an iron pickaxe then has about 25 blocks in it, enough to
	// gather the cobblestone for the next one.
	wornPct = 10
	// A failed replacement is retried this soon, as after losing a race for a
	// stack or a crafting table cell to another unit.
	upkeepRetryTicks = 100
	// With nothing to make a tool from, the deposit chest is looked in again
	// this often: a minute.
	upkeepRecheckTicks = 1200
	// Failures in a row after which even the short retry waits the long one.
	upkeepTries  = 3
	needsPickaxe = "needs a tool: no pickaxe, and could not make or fetch one"
	stuckPickaxe = "needs a tool: no room to move the pickaxe onto the hotbar"
	// How far from the deposit chest a standing crafting table is used.
	tableSearch = 6
	tableStand  = 2.5

	craftingTable = "crafting_table"
	stickItem     = "stick"
	cobbleItem    = "cobblestone"
)

var woodKinds = []string{"oak", "spruce", "birch", "jungle", "acacia", "dark_oak", "mangrove", "cherry", "pale_oak"}

var toolTiers = []string{"netherite", "diamond", "iron", "stone", "copper", "golden", "wooden"}

func names(prefixes []string, suffix string) []string {
	out := make([]string, len(prefixes))
	for i, p := range prefixes {
		out[i] = p + "_" + suffix
	}
	return out
}

type toolState int

const (
	toolNone toolState = iota
	toolWorn
	toolGood
)

// toolUser is a gathering skill that can be left part way for a new tool.
type toolUser interface {
	Skill
	Stopper
	Resumer
	// atRest says the unit can walk away now without stranding itself or
	// leaving a drop behind.
	atRest() bool
	// absorb raises the counts the skill started from by what the replacement
	// brought, so that none of it is taken for something gathered.
	absorb(before, after belief.Snapshot)
	gathered() int
	// needTier is the pickaxe tier the work takes to get all it is after.
	needTier() int
}

func (m *Mine) needTier() int { return m.minTier }
func (f *Fell) needTier() int { return f.mine.minTier }

func (m *MineShaft) needTier() int {
	tier := 0
	for _, k := range m.oreBlocks {
		tier = max(tier, k.Tier)
	}
	return tier
}

func (m *Mine) atRest() bool {
	if m.hold || m.phase == mPickup {
		return false
	}
	// A block just gone still has its drop to collect.
	if m.phase == mBreak && m.breakStarted {
		if name, known := m.world.Block(m.target); known && name != m.block {
			return false
		}
	}
	return true
}

func (m *Mine) absorb(before, after belief.Snapshot) {
	if m.started {
		m.baseline += max(count(after, m.item)-count(before, m.item), 0)
		// Pickups are noticed as a rise over the last count, which the
		// replacement may have moved either way.
		m.have = count(m.self(), m.item)
	}
}

func (m *Mine) gathered() int {
	if !m.started {
		return 0
	}
	return max(count(m.self(), m.item)-m.baseline, 0)
}

func (f *Fell) atRest() bool { return f.phase == fMine && f.mine.atRest() }
func (f *Fell) absorb(before, after belief.Snapshot) {
	f.mine.absorb(before, after)
}
func (f *Fell) gathered() int { return f.mine.gathered() }

// A shaft is left between steps, where the unit stands on its own stair and
// has walked over what the last one dropped. Mid step it is left only with no
// pickaxe, when it could not go on anyway.
func (m *MineShaft) atRest() bool {
	switch m.phase {
	case shArm, shEntrance:
		return true
	case shSeg:
		return m.si < len(m.steps) && !m.goalsMet()
	case shDig:
		_, _, armed := bestPickaxe(m.self(), 0)
		return !armed
	}
	return false
}

// A shaft deposits everything it holds beyond what it started with, so what
// the replacement brought is counted as started with, the new tool included.
func (m *MineShaft) absorb(before, after belief.Snapshot) {
	if !m.started {
		return
	}
	for _, it := range after.Inventory {
		if _, done := m.base[it.Name]; !done {
			m.base[it.Name] = 0
		}
	}
	for name := range m.base {
		m.base[name] += max(count(after, name)-count(before, name), 0)
	}
}

func (m *MineShaft) gathered() int { return m.dug }

// WornTool says the only tool of the kind the unit holds is close enough to
// breaking that upkeep would replace it.
func WornTool(s belief.Snapshot, kind string) bool {
	return (&ToolUpkeep{kind: kind}).state(s) == toolWorn
}

// errNoMaterials is a replacement with nothing to be made from.
var errNoMaterials = errors.New("nothing to make a tool from")

// ToolUpkeep runs a gathering skill and keeps the unit supplied with the tool
// it digs with, as a player would: from what it carries, else from its deposit
// chest, crafting one if there is none to take.
//
// A pickaxe is required, because stone broken by hand drops nothing; without
// one the skill waits. A log drops to a bare hand, so a unit with no axe
// carries on and makes one once it holds the wood.
type ToolUpkeep struct {
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	// table is a crafting table known to stand somewhere, and noChest says
	// chest is only where to work, with nothing to take from.
	table   *protocol.BlockPos
	noChest bool
	kind    string
	inner   toolUser
	log     Logger
	opts    []Option

	chain  Skill
	before belief.Snapshot
	// bringing is a move to the hotbar under way, and holdWait the ticks
	// before another is tried after one that failed.
	bringing, holdFailed bool
	holdWait             int
	// keptOff says a better tool was left in the inventory, so it is said once.
	keptOff bool
	// frozen is the progress reported while the inventory holds what a
	// replacement took out to spend.
	frozen int
	*upkeepBackoff
	waiting string
}

// upkeepBackoff is what failed replacements have taught about when to try
// again.
type upkeepBackoff struct {
	// craftWait and visitWait are the ticks before the next replacement from
	// what is carried, and before the next look in the chest.
	craftWait, visitWait int
	fails                int
	short                bool
}

// UpkeepMemory carries the backoff from one task to the next. Every task builds
// its skills afresh, which would otherwise start the quick retries again for
// ever. A unit has one. Tasks can be built at the same moment, so the lookup is
// locked; only the running task touches what it finds.
type UpkeepMemory struct {
	mu    sync.Mutex
	tools map[string]*upkeepBackoff
}

func NewUpkeepMemory() *UpkeepMemory { return &UpkeepMemory{tools: map[string]*upkeepBackoff{}} }

func (m *UpkeepMemory) backoff(kind string) *upkeepBackoff {
	if m == nil {
		return &upkeepBackoff{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tools[kind] == nil {
		m.tools[kind] = &upkeepBackoff{}
	}
	return m.tools[kind]
}

// NewToolUpkeep wraps a Mine, Fell or MineShaft that digs with a tool of the
// kind, "pickaxe" or "axe". chest is where the unit may look for a tool or for
// materials. Any other skill is returned as it is.
func NewToolUpkeep(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, kind string, inner Skill, opts ...Option) Skill {
	tu, ok := inner.(toolUser)
	if !ok || (kind != "pickaxe" && kind != "axe") {
		return inner
	}
	var mine *Mine
	switch s := inner.(type) {
	case *Mine:
		mine = s
	case *Fell:
		mine = s.mine
	case *MineShaft:
		s.upkept = true
	}
	if mine != nil {
		mine.upkept, mine.bare = true, kind == "axe"
	}
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &ToolUpkeep{upkeepBackoff: o.memory.backoff(kind), world: world, self: self, chest: chest, kind: kind, inner: tu, log: o.log, opts: opts}
}

// NewToolUpkeepAt is NewToolUpkeep for a unit that works from a crafting
// table: it is used where it stands, and chest may be nil for a unit with
// nowhere to take materials from.
func NewToolUpkeepAt(world ChestWorld, self func() belief.Snapshot, table protocol.BlockPos, chest *protocol.BlockPos, kind string, inner Skill, opts ...Option) Skill {
	at := table
	if chest != nil {
		at = *chest
	}
	sk := NewToolUpkeep(world, self, at, kind, inner, opts...)
	if u, ok := sk.(*ToolUpkeep); ok {
		u.table, u.noChest = &table, chest == nil
	}
	return sk
}

func (u *ToolUpkeep) Name() string { return u.inner.Name() }

// Ready does not ask for the tool: getting one is part of the work.
func (u *ToolUpkeep) Ready(s belief.Snapshot) error { return overworld(s) }

func (u *ToolUpkeep) Progress() int {
	if u.chain != nil || u.bringing {
		return u.frozen
	}
	return u.inner.gathered()
}

func (u *ToolUpkeep) Spent() bool {
	s, ok := u.inner.(Spender)
	return ok && s.Spent()
}

func (u *ToolUpkeep) Stalled() bool {
	s, ok := u.inner.(Spender)
	return ok && s.Stalled()
}

func (u *ToolUpkeep) Waiting() (string, bool) {
	if u.waiting == "" && u.chain != nil {
		return waitingOf(u.chain)
	}
	if w, ok := u.inner.(Waiter); ok && u.waiting == "" && !u.bringing {
		return w.Waiting()
	}
	return u.waiting, u.waiting != ""
}

// Seen is what the replacement under way last saw of a chest.
func (u *ToolUpkeep) Seen() (ChestSeen, bool) {
	if sr, ok := u.chain.(Seer); ok {
		return sr.Seen()
	}
	return ChestSeen{}, false
}

func (u *ToolUpkeep) Stop(a Actuator) {
	if u.chain != nil {
		if st, ok := u.chain.(Stopper); ok {
			st.Stop(a)
		}
		return
	}
	u.inner.Stop(a)
}

func (u *ToolUpkeep) Resume() {
	// Whatever interrupted may have changed the hotbar; the move is judged
	// afresh.
	u.bringing = false
	if u.chain == nil {
		u.inner.Resume()
		return
	}
	if rs, ok := u.chain.(Resumer); ok {
		rs.Resume()
	}
}

func (u *ToolUpkeep) state(s belief.Snapshot) toolState {
	best := toolNone
	for _, it := range s.Inventory {
		if it.Count < 1 || inventory.ToolKind(it.Name) != u.kind {
			continue
		}
		if it.DurabilityPct == nil || *it.DurabilityPct > wornPct {
			return toolGood
		}
		best = toolWorn
	}
	return best
}

// stowed names a tool in the main inventory that belongs on the hotbar: one
// with wear to spare when the hotbar has none such, a worn one when the hotbar
// has no tool of the kind at all, or a sound one of a tier the work needs and
// none on the hotbar reaches. n is how many of that item the hotbar must hold
// to have it.
//
// A worn tool is never brought up for its tier: the first rule would at once
// put a sound one back in its place, and the two would be swapped for ever. So
// an item counts for its tier only when the copy the actuator would move is a
// sound one. A replacement is owed either way, so there that only settles
// between two of the same tier.
func (u *ToolUpkeep) stowed(s belief.Snapshot) (name string, n int, ok bool) {
	need := u.inner.needTier()
	worn := ""
	onBar, soundBar := false, false
	barTier, tier := -1, -1
	// moves says the copy of name the actuator would move is a sound one.
	moves := false
	up, upTier := "", -1
	for _, it := range s.Inventory {
		if it.Count < 1 || inventory.ToolKind(it.Name) != u.kind {
			continue
		}
		// A tier past what the work needs gets nothing more out of it.
		t, _ := pickaxeTier(it.Name)
		t = min(t, need)
		good := hasSpareWear(it)
		switch {
		case it.Slot < hotbarSlots:
			onBar, soundBar, barTier = true, soundBar || good, max(barTier, t)
		case !good:
			worn = it.Name
		default:
			m := movesSound(s, it.Name)
			if t > tier || t == tier && (m || !moves) {
				name, tier, moves = it.Name, t, m
			}
			if m && t >= upTier {
				up, upTier = it.Name, t
			}
		}
	}
	if soundBar {
		if upTier <= barTier {
			return "", 0, false
		}
		name = up
		if kept, free := makesWay(s, u.kind); !free {
			if !u.keptOff {
				u.keptOff = true
				u.emit("tool_upgrade_blocked", map[string]any{"tool": u.kind, "item": name, "kept": kept})
			}
			return "", 0, false
		}
	} else if name == "" && !onBar {
		name = worn
	}
	n = 1
	for _, it := range s.Inventory {
		if it.Slot < hotbarSlots && it.Name == name {
			n += it.Count
		}
	}
	return name, n, name != ""
}

func hasSpareWear(it belief.Item) bool {
	return it.DurabilityPct == nil || *it.DurabilityPct > wornPct
}

// movesSound says the stack of an item the actuator would move from the main
// inventory, a plain one before a named or enchanted one and then the least
// damaged, has wear to spare. It is asked by name, not by slot.
func movesSound(s belief.Snapshot, item string) bool {
	var moved belief.Item
	found, special := false, false
	for _, it := range s.Inventory {
		if it.Name != item || it.Count < 1 || it.Slot < hotbarSlots {
			continue
		}
		kept := inventory.Special(it.Wire)
		if !found || special && !kept || special == kept && wearLeft(it) > wearLeft(moved) {
			moved, found, special = it, true, kept
		}
	}
	return found && hasSpareWear(moved)
}

// makesWay reports what the actuator would put away to bring a tool up, and
// whether the unit can do without it on the hotbar: nothing, or a tool of the
// same kind. The actuator chooses, so this follows its choice: nothing while a
// hotbar slot is empty, else the last stack of several, else the last slot.
func makesWay(s belief.Snapshot, kind string) (string, bool) {
	var bar [hotbarSlots]belief.Item
	stored := 0
	for _, it := range s.Inventory {
		switch {
		case it.Count < 1:
		case it.Slot < hotbarSlots:
			bar[it.Slot] = it
		default:
			stored++
		}
	}
	out := bar[hotbarSlots-1]
	for slot := hotbarSlots - 1; slot >= 0; slot-- {
		it := bar[slot]
		if it.Count == 0 {
			return "", true
		}
		if out.Count == 1 && it.Count > 1 {
			out = it
		}
	}
	if stored == inventorySlots-hotbarSlots {
		return "a full inventory", false
	}
	return out.Name, inventory.ToolKind(out.Name) == kind
}

// bringUp moves the tool onto the hotbar, standing still until it arrives.
func (u *ToolUpkeep) bringUp(a Actuator, h holder, name string, n int) (Status, error) {
	if !u.bringing {
		u.frozen = u.inner.gathered()
		u.inner.Stop(a)
		u.bringing = true
	}
	before := a.Ticks()
	err := h.Hold(name, n)
	if !errors.Is(err, act.ErrItemMoving) {
		u.bringing = false
		u.inner.Resume()
		// Asked again only after a rest, in case the unit's own view of the
		// hotbar is slower than the server's answer or the move failed.
		u.holdWait = upkeepRetryTicks
		u.holdFailed = err != nil
		if err != nil {
			u.emit("tool_replace_failed", map[string]any{"tool": u.kind, "error": err.Error()})
		}
	}
	if a.Ticks() == before {
		p := a.Pose()
		if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
			return Failed, err
		}
	}
	return Running, nil
}

func (u *ToolUpkeep) emit(event string, fields map[string]any) {
	if u.log != nil {
		u.log.Info(event, fields)
	}
}

func (u *ToolUpkeep) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		u.Stop(a)
		return Failed, err
	}
	u.craftWait = max(u.craftWait-1, 0)
	u.visitWait = max(u.visitWait-1, 0)
	u.holdWait = max(u.holdWait-1, 0)
	// A fell is not stepped while a tool is made, and a drop can arrive then.
	if f, ok := u.inner.(*Fell); ok {
		f.tally()
	}
	if u.chain != nil {
		st, err := u.chain.Step(ctx, a)
		if st != Running {
			u.endChain(st, err)
		}
		return Running, nil
	}
	s := u.self()
	state := u.state(s)
	// A tool that turned up by some other way ends the spell of failures.
	if state == toolGood {
		u.fails, u.craftWait, u.visitWait, u.short = 0, 0, 0, false
	}
	// A worn tool on the hotbar still digs, so the unit is not waiting.
	onBar := carries(s, u.kind)
	if onBar {
		u.waiting = ""
	}
	// A pickaxe that could not be moved and has since gone leaves nothing to
	// be stuck on, and another is to be made or fetched.
	if onBar || state == toolNone {
		u.holdFailed = false
	}
	if h, ok := a.(holder); ok && state != toolNone && (u.bringing || u.holdWait == 0 && u.inner.atRest()) {
		if name, n, ok := u.stowed(s); ok {
			return u.bringUp(a, h, name, n)
		}
		if u.bringing {
			u.bringing = false
			u.inner.Resume()
		}
	}
	if u.kind == "pickaxe" && !onBar && u.holdFailed && u.inner.atRest() {
		return u.wait(a, stuckPickaxe)
	}
	if state != toolGood && u.inner.atRest() {
		chain := u.emptying(a)
		if chain == nil {
			chain = u.replacement(s)
		}
		if chain != nil {
			u.frozen = u.inner.gathered()
			u.inner.Stop(a)
			u.chain, u.before = chain, s
			u.emit("tool_replacing", map[string]any{"tool": u.kind, "worn": state == toolWorn})
			return Running, nil
		}
		if state == toolNone && u.kind == "pickaxe" {
			// A retry that is only moments off, as after losing a race, is not
			// yet a want of anything.
			if u.craftWait > 0 && !u.short && u.fails < upkeepTries {
				return u.idle(a)
			}
			return u.wait(a, needsPickaxe)
		}
	}
	return u.inner.Step(ctx, a)
}

// gridEmptier is an actuator that can take back what is left in the crafting
// grid.
type gridEmptier interface {
	GridHeld() (own, table bool)
	EmptyGrid()
}

var _ gridEmptier = (*act.Actuator)(nil)

// wait holds the unit still and says why.
func (u *ToolUpkeep) wait(a Actuator, reason string) (Status, error) {
	if u.waiting != reason {
		u.waiting = reason
		u.emit("tool_needed", map[string]any{"tool": u.kind})
	}
	return u.idle(a)
}

func (u *ToolUpkeep) idle(a Actuator) (Status, error) {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}

func (u *ToolUpkeep) endChain(st Status, err error) {
	u.chain = nil
	s := u.self()
	// What it spent is left to be gathered again, so the task still ends
	// holding what was asked for.
	u.inner.absorb(u.before, s)
	u.inner.Resume()
	if st == Done && u.state(s) == toolGood {
		u.fails, u.waiting, u.short = 0, "", false
		u.emit("tool_replaced", map[string]any{"tool": u.kind})
		return
	}
	u.fails++
	u.craftWait = upkeepRetryTicks
	short := errors.Is(err, errNoMaterials) || st == Done
	if short || u.fails >= upkeepTries {
		u.visitWait = upkeepRecheckTicks
	}
	if u.fails >= upkeepTries {
		u.craftWait = upkeepRecheckTicks
	}
	// Said once per spell: the recheck would otherwise log it every minute.
	if !(short && u.short) {
		reason := "no new tool came of it"
		if err != nil {
			reason = err.Error()
		}
		u.emit("tool_replace_failed", map[string]any{"tool": u.kind, "error": reason})
	}
	u.short = short
}

// replacement is the chain that would get the unit a tool now, or nil when
// there is no point trying: it carries too little and looked in the chest a
// moment ago.
func (u *ToolUpkeep) replacement(s belief.Snapshot) Skill {
	build := NewLazy("replace_tool", u.self, u.craftSteps)
	if _, err := u.craftSteps(s); err == nil {
		if u.craftWait > 0 {
			return nil
		}
		return build
	}
	if u.noChest || u.visitWait > 0 {
		return nil
	}
	return &sequence{steps: []Skill{u.fetch(s), build}}
}

// emptying is the chain for a unit with something stuck in a crafting grid: it
// is not in the inventory, so it is taken back before a replacement is planned.
// nil when there is nothing to take back, or it was tried a moment ago.
func (u *ToolUpkeep) emptying(a Actuator) Skill {
	g, ok := a.(gridEmptier)
	if !ok || u.craftWait > 0 {
		return nil
	}
	own, table := g.GridHeld()
	var steps []Skill
	if own {
		steps = append(steps, emptyOwnGrid{})
	}
	// A table's cells are reached only while its window is open.
	if at, standing := u.standingTable(); table && standing {
		// Best effort: a table that cannot be walked to or opened must not
		// keep the unit from its chest.
		steps = append(steps, &bestEffort{sequence{steps: []Skill{
			NewNear(u.world, u.self, at, tableStand),
			&emptyTableGrid{Craft{world: u.world, self: u.self}},
		}}})
	}
	if len(steps) == 0 {
		return nil
	}
	return &sequence{steps: append(steps, NewLazy("replace_tool", u.self, u.planAfresh))}
}

// planAfresh plans a replacement from what the unit holds now.
func (u *ToolUpkeep) planAfresh(s belief.Snapshot) ([]Skill, error) {
	// What came back from a grid was the unit's already, so what the
	// replacement brings is counted from here.
	u.before = s
	steps, err := u.craftSteps(s)
	if err == nil || u.visitWait > 0 {
		return steps, err
	}
	return []Skill{u.fetch(s), NewLazy("replace_tool", u.self, u.craftSteps)}, nil
}

// standingTable is the crafting table to use if one stands: the one known to
// the task, else one near the chest.
func (u *ToolUpkeep) standingTable() (protocol.BlockPos, bool) {
	if u.table != nil {
		if name, known := u.world.Block(*u.table); known && name == craftingTable {
			return *u.table, true
		}
	}
	return findBlock(u.world, u.chest, craftingTable, tableSearch)
}

// bestEffort is a sequence whose failure does not end the chain around it.
type bestEffort struct{ sequence }

func (b *bestEffort) Step(ctx context.Context, a Actuator) (Status, error) {
	st, err := b.sequence.Step(ctx, a)
	if st != Failed || ctx.Err() != nil {
		return st, err
	}
	b.Stop(a)
	return Done, nil
}

// emptyOwnGrid takes back what is left in the unit's own grid.
type emptyOwnGrid struct{}

func (emptyOwnGrid) Name() string                { return "replace_tool" }
func (emptyOwnGrid) Ready(belief.Snapshot) error { return nil }

func (emptyOwnGrid) Step(_ context.Context, a Actuator) (Status, error) {
	if g, ok := a.(gridEmptier); ok {
		g.EmptyGrid()
	}
	return Done, nil
}

// emptyTableGrid opens the table within reach the way a craft does, takes back
// what is left in its grid and closes it.
type emptyTableGrid struct{ Craft }

func (e *emptyTableGrid) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return e.fail(a, err)
	}
	if e.phase == kOpen {
		o := e.waitOpen(a)
		if o.again {
			// The server lists the grids just after it opens the window, and
			// what only that listing knows of cannot be taken before it.
			o = e.idle(a)
		}
		return o.st, o.err
	}
	if !e.clicked {
		o := e.openTable(a, e.self())
		return o.st, o.err
	}
	if g, ok := a.(gridEmptier); ok {
		g.EmptyGrid()
	}
	o := e.finish(a)
	return o.st, o.err
}

// fetch takes a ready tool from the chest, and whatever one is made of.
func (u *ToolUpkeep) fetch(s belief.Snapshot) Skill {
	want := map[string]int{}
	if n := 2 - count(s, stickItem); n > 0 {
		want[stickItem] = n
	}
	if n := 3 - count(s, cobbleItem); n > 0 && u.kind == "pickaxe" {
		want[cobbleItem] = n
	}
	logs := names(woodKinds, "log")
	planks := names(woodKinds, "planks")
	opts := append(slices.Clone(u.opts),
		OneOf(1, names(toolTiers, u.kind)...),
		// Enough for a table, sticks and a wooden head.
		OneOf(max(3-countAny(s, logs), 0), logs...),
		OneOf(max(9-countAny(s, planks), 0), planks...))
	return NewWithdrawChest(u.world, u.self, u.chest, want, opts...)
}

// craftSteps plans a tool from what the unit holds. A stone head is made when
// the cobblestone is there, else a wooden one.
func (u *ToolUpkeep) craftSteps(s belief.Snapshot) ([]Skill, error) {
	if u.state(s) == toolGood {
		return []Skill{noop{}}, nil
	}
	tool, head := "stone_"+u.kind, 0
	if count(s, cobbleItem) < 3 {
		tool, head = "wooden_"+u.kind, 3
	}
	table, standing := u.standingTable()
	need := head
	if count(s, stickItem) < 2 {
		need += 2
	}
	if !standing && count(s, craftingTable) == 0 {
		need += 4
	}
	need -= countAny(s, names(woodKinds, "planks"))

	var out []Skill
	for _, wood := range woodKinds {
		n := min(count(s, wood+"_log"), (max(need, 0)+3)/4)
		if n == 0 {
			continue
		}
		planks := wood + "_planks"
		out = append(out, NewCraft(u.world, u.self, planks, count(s, planks)+4*n))
		need -= 4 * n
	}
	if need > 0 {
		return nil, errNoMaterials
	}
	if count(s, stickItem) < 2 {
		out = append(out, NewCraft(u.world, u.self, stickItem, 2))
	}
	if !standing {
		// After a failure the next cell is tried: one that reads as air can
		// still be refused, as with another unit standing in it.
		cell, ok := freeCellBeside(u.world, u.chest, u.fails)
		if !ok {
			return nil, errors.New("no room for a crafting table beside the chest")
		}
		table = cell
		if count(s, craftingTable) == 0 {
			out = append(out, NewCraft(u.world, u.self, craftingTable, 1))
		}
		out = append(out, NewPlaceBlock(u.world, u.self, cell, craftingTable, u.opts...))
	}
	return append(out,
		NewNear(u.world, u.self, table, tableStand),
		NewCraft(u.world, u.self, tool, count(s, tool)+1)), nil
}

func countAny(s belief.Snapshot, items []string) int {
	n := 0
	for _, it := range items {
		n += count(s, it)
	}
	return n
}

func findBlock(world ChestWorld, around protocol.BlockPos, name string, span int32) (protocol.BlockPos, bool) {
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := -span; dx <= span; dx++ {
			for dz := -span; dz <= span; dz++ {
				c := protocol.BlockPos{around.X() + dx, around.Y() + dy, around.Z() + dz}
				if got, known := world.Block(c); known && got == name {
					return c, true
				}
			}
		}
	}
	return protocol.BlockPos{}, false
}

// freeCellBeside is an empty cell next to the chest with ground under it. The
// cell above the chest is never used: a block there would keep the lid shut.
func freeCellBeside(world ChestWorld, chest protocol.BlockPos, nth int) (protocol.BlockPos, bool) {
	var free []protocol.BlockPos
	for _, d := range [][2]int32{{-1, 0}, {0, 1}, {0, -1}, {1, 0}, {-1, 1}, {-1, -1}, {1, 1}, {1, -1}} {
		c := protocol.BlockPos{chest.X() + d[0], chest.Y(), chest.Z() + d[1]}
		name, known := world.Block(c)
		below, under := world.Block(protocol.BlockPos{c.X(), c.Y() - 1, c.Z()})
		if known && name == "air" && under && below != "air" && !strings.Contains(below, "water") && !strings.Contains(below, "chest") {
			free = append(free, c)
		}
	}
	if len(free) == 0 {
		return protocol.BlockPos{}, false
	}
	return free[nth%len(free)], true
}

// noop is a step with nothing left to do.
type noop struct{}

func (noop) Name() string                { return "replace_tool" }
func (noop) Ready(belief.Snapshot) error { return nil }

func (noop) Step(context.Context, Actuator) (Status, error) { return Done, nil }

// sequence runs skills in order.
type sequence struct {
	steps []Skill
	idx   int
	ready bool
}

func (q *sequence) Name() string                { return "replace_tool" }
func (q *sequence) Ready(belief.Snapshot) error { return nil }

func (q *sequence) Step(ctx context.Context, a Actuator) (Status, error) {
	for q.idx < len(q.steps) {
		sk := q.steps[q.idx]
		if !q.ready {
			if l, ok := sk.(*Lazy); ok {
				if err := l.Ready(l.self()); err != nil {
					return Failed, err
				}
			}
			q.ready = true
		}
		st, err := sk.Step(ctx, a)
		if st != Done {
			return st, err
		}
		q.idx++
		q.ready = false
	}
	return Done, nil
}

func (q *sequence) Stop(a Actuator) {
	if q.idx < len(q.steps) {
		if st, ok := q.steps[q.idx].(Stopper); ok {
			st.Stop(a)
		}
	}
}

func (q *sequence) Resume() {
	if q.idx < len(q.steps) {
		if rs, ok := q.steps[q.idx].(Resumer); ok {
			rs.Resume()
		}
	}
}

func (q *sequence) Seen() (ChestSeen, bool) {
	if q.idx < len(q.steps) {
		if sr, ok := q.steps[q.idx].(Seer); ok {
			return sr.Seen()
		}
	}
	return ChestSeen{}, false
}
