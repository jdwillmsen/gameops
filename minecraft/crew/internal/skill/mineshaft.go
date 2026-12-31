package skill

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

const (
	// Least wait after breaking under gravel or sand: the block is already
	// falling, in neither cell, for a few ticks before it lands.
	settleTicks = 8
	// A column that has not come down by then is not going to; the next look
	// at the cell decides what to do.
	settleCap = 100
	// Breaks of one cell before a column that keeps refilling is given up.
	maxCellBreaks = 12
	// Taller than any column of falling blocks the unit will reason about.
	maxFallingChain = 16
	// Cobblestone a unit keeps back from its deposit, and tops up from the
	// chest, to bridge a missing floor with.
	bridgeReserve = 16
	// How near the middle of a cell a unit must get to be clear of the next.
	asideSlack = 0.15
	// How long a unit waits, at the start, for its kit to be issued and the
	// ground at the entrance to load: both lag a join or a respawn by seconds.
	armWait = 600
	// Cells the unit looks down for the bottom of a drop before building over
	// it. An unseen bottom is refused, and a bound this far past a fatal fall
	// onto rock costs few caves worth crossing.
	maxDropScan = 64
)

type shaftPhase int

const (
	shEntrance shaftPhase = iota
	shSeg
	shDig
	shBreak
	shSettle
	shReach
	shWalk
	shReturn
	shDeposit
	shBridge
	shMend
	shStock
	shArm
	shClimb
	shTorch
	shOre
	shOreBreak
	shOrePick
)

// ShaftSpec is a stair shaft with branch tunnels off its bottom.
type ShaftSpec struct {
	// Entrance is the feet cell the shaft starts from, on open ground.
	Entrance protocol.BlockPos
	// Dir is the horizontal heading, one of the four axis unit vectors.
	Dir          [2]int32
	Depth        int
	Branches     int
	BranchLength int
	// Area bounds every cell the unit opens.
	Area  Area
	Chest protocol.BlockPos
	// Torches lights the way down: at each stand deep enough below the entrance
	// where the modelled light is under torchBelow, a torch goes on the cell
	// the unit just left. A unit with no torch digs on in the dark.
	Torches bool
	// Ores are the ore kinds the unit also takes: any block of one that shows
	// in the open air within reach of a stand and that the pickaxe can harvest.
	Ores []OreKind
	// OreGoal maps an item to the amount that ends the digging early once each
	// has been gained, so a unit sent for coal does not dig the whole plan. A
	// dive that ends with less than the goal fails after depositing what it
	// found: Done means the goal was met.
	OreGoal map[string]int
}

// shaftStep opens some cells from the previous stand and walks to the next.
type shaftStep struct {
	from, stand protocol.BlockPos
	// cells are opened top first, so what falls from above lands in a cell
	// that is still to be dug rather than behind the unit.
	cells []protocol.BlockPos
}

func up(c protocol.BlockPos, n int32) protocol.BlockPos {
	return protocol.BlockPos{c.X(), c.Y() + n, c.Z()}
}

// stairSteps descends one block per block forward. Three cells are opened
// per step because the unit steps down through the column it is entering.
func stairSteps(s ShaftSpec) []shaftStep {
	var out []shaftStep
	prev := s.Entrance
	for i := 1; i <= s.Depth; i++ {
		f := protocol.BlockPos{s.Entrance.X() + int32(i)*s.Dir[0], s.Entrance.Y() - int32(i), s.Entrance.Z() + int32(i)*s.Dir[1]}
		out = append(out, shaftStep{from: prev, stand: f, cells: []protocol.BlockPos{up(f, 2), up(f, 1), f}})
		prev = f
	}
	return out
}

// tunnelSteps digs a two-high tunnel level with bottom, in a direction.
func tunnelSteps(bottom protocol.BlockPos, dir [2]int32, length int) []shaftStep {
	var out []shaftStep
	prev := bottom
	for t := 1; t <= length; t++ {
		f := protocol.BlockPos{bottom.X() + int32(t)*dir[0], bottom.Y(), bottom.Z() + int32(t)*dir[1]}
		out = append(out, shaftStep{from: prev, stand: f, cells: []protocol.BlockPos{up(f, 1), f}})
		prev = f
	}
	return out
}

// branchDirs lists the headings branches take off the bottom: ahead, left,
// then right.
func branchDirs(d [2]int32) [3][2]int32 {
	return [3][2]int32{d, {d[1], -d[0]}, {-d[1], d[0]}}
}

// validate checks the request and that the full plan lies inside the area.
func (s ShaftSpec) validate() error {
	switch s.Dir {
	case [2]int32{1, 0}, [2]int32{-1, 0}, [2]int32{0, 1}, [2]int32{0, -1}:
	default:
		return errors.New("the heading must be one axis direction")
	}
	if s.Depth < 1 {
		return errors.New("the shaft needs a depth of at least 1")
	}
	if s.Branches < 0 || s.Branches > 3 || (s.Branches > 0 && s.BranchLength < 1) {
		return errors.New("branches need 0 to 3 tunnels of at least 1 cell")
	}
	if !s.Area.contains(s.Entrance) {
		return errors.New("the entrance is outside the area")
	}
	steps := stairSteps(s)
	bottom := steps[len(steps)-1].stand
	for j := 0; j < s.Branches; j++ {
		steps = append(steps, tunnelSteps(bottom, branchDirs(s.Dir)[j], s.BranchLength)...)
	}
	for _, st := range steps {
		for _, c := range st.cells {
			if !s.Area.contains(c) {
				return errors.New("the plan reaches outside the area")
			}
		}
	}
	return nil
}

// MineShaft digs a stair shaft, tunnels branches off its bottom, climbs out
// and puts everything it gained into a chest.
type MineShaft struct {
	world ChestWorld
	self  func() belief.Snapshot
	spec  ShaftSpec
	log   Logger

	started bool
	base    map[string]int
	phase   shaftPhase

	seg    int
	steps  []shaftStep
	si, ci int
	// at is the last stand reached; the shaft's bottom once it is done.
	at        protocol.BlockPos
	bottom    protocol.BlockPos
	stepsDone int
	dug       int
	// cutShort says a heading ended for something that may have passed by the
	// next run, and finished that the dive got as far as its last deposit.
	cutShort   bool
	finished   bool
	tries      int
	reachTried bool
	settleNext bool
	waited     int
	calm       int
	selected   bool
	// upkept says something else keeps the unit in pickaxes, and held is the
	// one selected, chosen again once its slot no longer holds it.
	upkept bool
	held   belief.Item
	// Ticks stood waiting for a pickaxe in place of one that broke.
	awaited int
	// rested says the unit has stood still once before the step in hand, the
	// only moment a worn pickaxe can be replaced while it still digs.
	rested bool
	brk    cellBreak
	nav    *navigator

	deposits []Skill
	sub      Skill
	// bridgeAt is the floor cell being filled, and bridgeThen the phase to go
	// on with once it holds; mendThen is where the stair repair returns to.
	bridgeAt   protocol.BlockPos
	bridgeThen shaftPhase
	mendThen   shaftPhase
	mendTried  bool
	// anchored is the floor cell that was last given a block to stand against,
	// so a floor that still cannot be placed is given up, not anchored again.
	anchored  protocol.BlockPos
	anchors   bool
	climbs    int
	climbThen shaftPhase
	cl        *climber
	// journal records the climb's blocks, so they are taken down again.
	journal *scaffold.Journal
	traps   *TrapMemory

	// torchFrom is the stand the unit just left, the cell a torch goes on.
	torchFrom protocol.BlockPos
	noTorches bool
	// oreBlocks maps a block name to the ore it holds; oreSkip are the cells
	// ruled out, oreAt the one being broken and oreRest where its drop lands.
	oreBlocks map[string]OreKind
	oreSkip   map[protocol.BlockPos]bool
	oreAt     protocol.BlockPos
	oreRest   protocol.BlockPos
	oreKind   OreKind
	oreCount  int
	// shortfall names the first goal item the dive gained too little of,
	// worked out before the deposits empty the inventory it is read from.
	shortfall string
	gained    int
	wanted    int
	pickInit  bool
	// floors are the cells the planned stands rest on; breaking one would
	// leave a hole in the unit's own stair.
	floors map[protocol.BlockPos]bool
	pol    inventory.Policy
	// full says the bag could take no more of the ore the dive came back short of.
	full bool
}

// NewMineShaft refuses a plan that would open a cell outside the area.
func NewMineShaft(world ChestWorld, self func() belief.Snapshot, spec ShaftSpec, opts ...Option) (Skill, error) {
	if err := spec.validate(); err != nil {
		return nil, err
	}
	var o options
	for _, f := range opts {
		f(&o)
	}
	m := &MineShaft{world: world, self: self, spec: spec, pol: policyOf(opts), log: o.log, journal: o.scaffold, traps: o.traps, at: spec.Entrance, phase: shArm}
	if len(spec.Ores) > 0 {
		m.oreBlocks, m.oreSkip, m.floors = map[string]OreKind{}, map[protocol.BlockPos]bool{}, plannedFloors(spec)
		for _, k := range spec.Ores {
			for _, b := range k.Blocks {
				m.oreBlocks[b] = k
			}
		}
	}
	return m, nil
}

func (m *MineShaft) Name() string { return "mine_shaft" }

// Progress counts the cells opened.
func (m *MineShaft) Progress() int { return m.dug }

// Spent reports a dive that opened nothing and met nothing that could pass, so
// the next one would find the same.
func (m *MineShaft) Spent() bool { return m.finished && m.dug == 0 && !m.cutShort }

// Stalled reports a dive that opened nothing but left cells it may yet reach.
func (m *MineShaft) Stalled() bool { return m.finished && m.dug == 0 && m.cutShort }

func (m *MineShaft) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	return nil
}

func (m *MineShaft) emit(event string, fields map[string]any) {
	if m.log != nil {
		m.log.Info(event, fields)
	}
}

// Stop releases the server's break session when the skill is abandoned.
func (m *MineShaft) Stop(a Actuator) {
	if m.brk.open {
		m.brk.open = false
		p := a.Pose()
		_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: m.brk.pos, Phase: act.BreakAbort}})
		return
	}
	if m.cl != nil {
		m.cl.stop(a)
	}
	if st, ok := m.sub.(Stopper); ok {
		st.Stop(a)
	}
}

// Resume forgets where in a step the skill was and keeps what it did: the
// steps taken, the cells opened and the tries on the cell in hand.
func (m *MineShaft) Resume() {
	m.nav, m.brk, m.selected, m.waited, m.reachTried = nil, cellBreak{}, false, 0, false
	// The wait for a pickaxe in place of one that broke is kept: a fight
	// must not start those seconds again.
	switch m.phase {
	case shBreak, shSettle, shReach:
		m.phase = shDig
	case shDeposit:
		if r, ok := m.sub.(Resumer); ok {
			r.Resume()
		}
	case shArm:
		m.waited = 0
	case shTorch:
		// The torch is tried again at the next dark stand. This one's ore goes
		// unlooked at, so a dive for ore cannot say there is none left.
		m.cutShort = m.cutShort || len(m.oreBlocks) > 0
		m.sub, m.phase = nil, shSeg
	case shOreBreak, shOrePick:
		m.pickInit, m.phase = false, shOre
	case shClimb:
		// A climb broken off before its first block is not one spent.
		if m.cl != nil && m.cl.built == 0 && !m.cl.placed {
			m.climbs--
		}
		m.cl, m.phase = nil, m.climbThen
	case shStock:
		if r, ok := m.sub.(Resumer); ok {
			r.Resume()
		}
	case shBridge:
		// The placement is asked again from the top: it reads the world, so
		// a block that did land is not placed twice.
		m.sub, m.phase, m.anchors = nil, m.bridgeThen, false
	case shMend:
		m.sub = nil
	}
}

func (m *MineShaft) fail(a Actuator, err error) (Status, error) {
	m.Stop(a)
	return Failed, err
}

func (m *MineShaft) failed(a Actuator, err error) outcome {
	st, err := m.fail(a, err)
	return outcome{st: st, err: err}
}

func (m *MineShaft) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return m.fail(a, err)
	}
	snap := m.self()
	if err := overworld(snap); err != nil {
		return m.fail(a, err)
	}
	if !m.started {
		m.started, m.base = true, map[string]int{}
		for _, it := range snap.Inventory {
			m.base[it.Name] += it.Count
		}
	}
	for {
		var o outcome
		switch m.phase {
		case shArm:
			o = m.arm(a)
		case shTorch:
			o = m.torch(ctx, a)
		case shOre:
			o = m.ore(a, snap)
		case shOreBreak:
			o = m.oreBreak(a)
		case shOrePick:
			o = m.orePick(a)
		case shClimb:
			o = m.climb(a)
		case shStock:
			o = m.stock(ctx, a)
		case shEntrance:
			o = m.walk(a, m.spec.Entrance, arriveSlack, func() { m.startSegment(0) }, "walking to the entrance")
		case shSeg:
			o = m.segment(a)
		case shDig:
			o = m.dig(a, snap)
		case shBreak:
			o = m.breakCell(a)
		case shSettle:
			o = m.settle(a)
		case shReach:
			o = m.walk(a, m.steps[m.si].from, pickupStand, func() { m.phase, m.reachTried = shDig, true }, "")
		case shWalk:
			o = m.walk(a, m.steps[m.si].stand, pickupStand, m.stepDone, "")
		case shReturn:
			o = m.walk(a, m.spec.Entrance, arriveSlack, m.startDeposits, "climbing out")
		case shDeposit:
			o = m.deposit(ctx, a)
		case shBridge:
			o = m.bridge(ctx, a)
		case shMend:
			o = m.mend()
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

// walk runs the navigator to a cell. A walk that fails ends the heading it
// was for, except the two that have no heading to give up.
func (m *MineShaft) walk(a Actuator, to protocol.BlockPos, within float64, then func(), what string) outcome {
	if m.nav == nil {
		m.nav = newNavigator(m.world, to, within)
	}
	st, err := m.nav.step(a)
	var te tickError
	if errors.As(err, &te) {
		return m.failed(a, te.err)
	}
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		m.nav = nil
		then()
		return next
	}
	m.nav = nil
	if what != "" && !m.mendTried && m.firstVoid() >= 0 {
		// A stair with a missing floor is what cut the unit off from its goal;
		// mend it from the side the unit is on, then try again.
		m.mendTried, m.mendThen, m.phase = true, m.phase, shMend
		return next
	}
	if what != "" && m.climbs < 2 {
		// No walking path and no stair floor to mend: the unit is cut off from
		// the stair, as after a knockback into a cave beneath it. Build its way up.
		m.climbs++
		m.cl = &climber{world: m.world, self: m.self, goal: to, log: m.log, traps: m.traps}
		if journal := m.journal; journal != nil {
			dim := m.self().Dimension
			m.cl.record = func(c protocol.BlockPos, name string) error { return journal.Add(dim, c, name) }
		}
		m.climbThen, m.phase = m.phase, shClimb
		return next
	}
	if what != "" {
		return m.failed(a, fmt.Errorf("%s: %w", what, err))
	}
	return m.abort("blocked")
}

func (m *MineShaft) startSegment(n int) {
	m.seg, m.si, m.ci, m.tries, m.reachTried, m.rested = n, 0, 0, 0, false, false
	m.phase = shSeg
	switch {
	case n == 0:
		m.steps = stairSteps(m.spec)
	case n <= m.spec.Branches:
		// Back to the junction first, then out along the branch.
		m.steps = append([]shaftStep{{from: m.at, stand: m.bottom}}, tunnelSteps(m.bottom, branchDirs(m.spec.Dir)[n-1], m.spec.BranchLength)...)
	default:
		m.phase, m.mendThen = shMend, shReturn
	}
}

func (m *MineShaft) endSegment() {
	if m.seg == 0 {
		m.bottom = m.at
	}
	m.startSegment(m.seg + 1)
}

func (m *MineShaft) stepDone() {
	m.torchFrom, m.at = m.at, m.steps[m.si].stand
	if m.seg == 0 {
		m.stepsDone++
	}
	m.si, m.ci, m.tries, m.reachTried, m.rested = m.si+1, 0, 0, false, false
	m.phase = shTorch
}

// abort rules out the rest of the heading the skill is on. The shaft failing
// at its first step is the task's failure; anything later leaves the unit
// with what it has dug and goes on to the next heading.
func (m *MineShaft) abort(kind string) outcome {
	heading := "branch"
	if m.seg == 0 {
		heading = "shaft"
	}
	m.emit("mine_hazard", map[string]any{"kind": kind, "heading": heading, "step": m.si, "opened": m.dug})
	m.nav, m.brk = nil, cellBreak{}
	switch kind {
	case "lava", "water", "magma", "area", "deep":
	default:
		m.cutShort = true
	}
	if m.seg == 0 && m.stepsDone == 0 {
		return outcome{st: Failed, err: fmt.Errorf("the shaft is blocked at its first step: %s", kind)}
	}
	m.endSegment()
	return next
}

// segment checks a whole step before any of it is dug, so a hazard anywhere
// in it leaves every cell closed.
func (m *MineShaft) segment(a Actuator) outcome {
	if m.si >= len(m.steps) {
		m.endSegment()
		return next
	}
	if m.goalsMet() {
		m.phase, m.mendThen = shMend, shReturn
		return next
	}
	if m.upkept && !m.rested {
		m.rested = true
		return m.idle(a)
	}
	st := m.steps[m.si]
	for _, c := range st.cells {
		if kind := m.hazard(c); kind != "" {
			return m.abort(kind)
		}
	}
	if len(st.cells) > 0 {
		kind := m.floor(st.stand)
		if kind == "void" {
			if kind = m.drop(st.stand); kind == "" {
				return m.startBridge(up(st.stand, -1), shSeg)
			}
		}
		if kind != "" {
			return m.abort(kind)
		}
		m.phase = shDig
		return next
	}
	m.phase = shWalk
	return next
}

// dig opens the cells of the step in turn.
func (m *MineShaft) dig(a Actuator, snap belief.Snapshot) outcome {
	st := m.steps[m.si]
	for m.ci < len(st.cells) {
		c := st.cells[m.ci]
		name, known := m.world.Block(c)
		if !known {
			return m.abort("unknown")
		}
		if path.Passable(name) {
			m.ci, m.tries = m.ci+1, 0
			continue
		}
		if kind := m.hazard(c); kind != "" {
			return m.abort(kind)
		}
		if m.tries >= maxCellBreaks {
			return m.abort("unstable")
		}
		p := a.Pose()
		feet := cellOf(p.Feet)
		below := c.X() == feet.X() && c.Z() == feet.Z() && c.Y() < feet.Y()
		if below || centre(c).Sub(eyeOf(p.Feet)).Len() > mineReach {
			if m.reachTried {
				return m.abort("unreachable")
			}
			m.phase = shReach
			return next
		}
		if _, _, armed := bestPickaxe(snap, 0); !armed && m.upkept {
			return m.idle(a)
		}
		if m.awaitPickaxe(snap) {
			return m.idle(a)
		}
		if _, err := m.selectPickaxe(a, snap); err != nil {
			return m.failed(a, err)
		}
		m.tries++
		m.brk = cellBreak{pos: c, name: name}
		m.settleNext = isFalling(m.nameAt(up(c, 1)))
		m.phase = shBreak
		return next
	}
	for i, c := range st.cells {
		if name, known := m.world.Block(c); !known || !path.Passable(name) {
			m.ci = i
			return next
		}
	}
	m.phase = shWalk
	return next
}

// awaitPickaxe says to stand a tick longer for a pickaxe in place of one that
// broke. A unit that has held none this dive is not waiting for one.
func (m *MineShaft) awaitPickaxe(snap belief.Snapshot) bool {
	if _, _, ok := bestPickaxe(snap, m.needTier()); ok {
		m.awaited = 0
		return false
	}
	if m.upkept || m.held.Name == "" || m.awaited >= toolWait {
		return false
	}
	m.awaited++
	return true
}

// selectPickaxe holds the best pickaxe on the hotbar, once, and reports its
// tier. The best one: a stone pickaxe takes iron where a wooden one drops
// nothing.
func (m *MineShaft) selectPickaxe(a Actuator, snap belief.Snapshot) (int, error) {
	tool, tier, ok := bestPickaxe(snap, m.needTier())
	if !ok {
		return 0, errors.New("no pickaxe in inventory")
	}
	if m.selected && !stillHeld(snap, m.held) {
		m.selected = false
	}
	if !m.selected {
		if err := a.SelectHotbar(tool.Slot, tool); err != nil {
			return 0, err
		}
		m.selected, m.held = true, tool
	}
	return tier, nil
}

// idle sends the tick's one input and nothing else.
func (m *MineShaft) idle(a Actuator) outcome {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

func (m *MineShaft) breakCell(a Actuator) outcome {
	p := a.Pose()
	done, err := driveBreak(m.world, &m.brk, a, p)
	if err != nil {
		return m.failed(a, err)
	}
	if !done {
		return outcome{st: Running}
	}
	m.dug++
	m.waited, m.calm = 0, 0
	m.phase = shDig
	if m.settleNext {
		m.phase = shSettle
	}
	return next
}

// settle idles while what the break left unsupported falls, so the next look
// at the cell sees it. The server may sit on the fall for a while, and once it
// lets go the block is in the air with nothing above the cell, so the minimum
// wait counts from the last tick the block above was still falling kind.
func (m *MineShaft) settle(a Actuator) outcome {
	m.waited++
	m.calm++
	if isFalling(m.nameAt(up(m.brk.pos, 1))) {
		m.calm = 0
	}
	if m.waited > settleCap || m.calm > settleTicks {
		m.phase = shDig
		return next
	}
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

func (m *MineShaft) nameAt(c protocol.BlockPos) string {
	n, _ := m.world.Block(c)
	return n
}

// startDeposits queues a deposit for every item the unit has more of than it
// started with, which is what the digging dropped.
func (m *MineShaft) startDeposits() {
	snap := m.self()
	m.shortfall, m.gained, m.wanted = m.goalShortfall()
	m.full = m.shortfall != "" && roomFor(snap, m.shortfall) == 0
	have := map[string]int{}
	for _, it := range snap.Inventory {
		have[it.Name] += it.Count
	}
	var names []string
	for name, n := range have {
		if n > m.keep(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		m.deposits = append(m.deposits, NewDepositChest(m.world, m.self, m.spec.Chest, name, have[name]-m.keep(name), WithLogger(m.log)))
	}
	m.phase = shDeposit
}

func (m *MineShaft) deposit(ctx context.Context, a Actuator) outcome {
	if m.sub == nil {
		if len(m.deposits) == 0 {
			m.finished = true
			m.emit("mine_done", map[string]any{"opened": m.dug, "depth": m.stepsDone})
			if m.shortfall != "" {
				// Everything the dive found is in the chest; the task did
				// not get what it was for, and a caller walking the ladder
				// must not take Done for that.
				err := fmt.Errorf("the dive found %d of %d %s", m.gained, m.wanted, m.shortfall)
				if m.full {
					err = fmt.Errorf("%w: %w", err, ErrInventoryFull)
				}
				return outcome{st: Failed, err: err}
			}
			return outcome{st: Done}
		}
		m.sub, m.deposits = m.deposits[0], m.deposits[1:]
	}
	st, err := m.sub.Step(ctx, a)
	switch st {
	case Failed:
		return m.failed(a, err)
	case Done:
		m.sub = nil
		return next
	}
	return outcome{st: Running}
}

// liquidKind names a block the unit must never let near an opened cell.
func liquidKind(name string) string {
	switch name {
	case "lava", "flowing_lava":
		return "lava"
	case "water", "flowing_water":
		return "water"
	case "magma":
		return "magma"
	}
	return ""
}

func isFalling(name string) bool {
	return name == "gravel" || name == "sand" || name == "red_sand" || strings.HasSuffix(name, "_concrete_powder")
}

// beside reads a neighbour of a cell about to open: its hazard, if any.
func (m *MineShaft) beside(c protocol.BlockPos) string {
	name, known := m.world.Block(c)
	if !known {
		return "unknown"
	}
	return liquidKind(name)
}

// hazard says why a cell must stay closed, or "" if it is safe to open. It
// reads the cell's six neighbours, and follows a column of falling blocks
// overhead to what caps it, since that is what lands in the cell and what the
// column's removal exposes.
func (m *MineShaft) hazard(c protocol.BlockPos) string {
	if !m.spec.Area.contains(c) {
		return "area"
	}
	for _, d := range [6][3]int32{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}} {
		if kind := m.beside(protocol.BlockPos{c.X() + d[0], c.Y() + d[1], c.Z() + d[2]}); kind != "" {
			return kind
		}
	}
	for k := int32(1); k <= maxFallingChain; k++ {
		o := up(c, k)
		name, known := m.world.Block(o)
		if !known {
			return "unknown"
		}
		if !isFalling(name) {
			return liquidKind(name)
		}
		for _, d := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			if kind := m.beside(protocol.BlockPos{o.X() + d[0], o.Y(), o.Z() + d[1]}); kind != "" {
				return kind
			}
		}
	}
	return "unstable"
}

// floor says why the unit could not stand on the cell it is about to step
// into: nothing solid under it.
func (m *MineShaft) floor(stand protocol.BlockPos) string {
	name, known := m.world.Block(up(stand, -1))
	switch {
	case !known:
		return "unknown"
	case liquidKind(name) != "":
		return liquidKind(name)
	case path.Passable(name):
		return "void"
	}
	return ""
}

// drop says why a floor must not be built out at stand over open air, or "".
// It follows the column under the stand and the four beside it, which are
// where a knock off a one-block stair lands, down to whatever stops a fall.
func (m *MineShaft) drop(stand protocol.BlockPos) string {
	columns := [...]protocol.BlockPos{
		up(stand, -1),
		{stand.X() + 1, stand.Y(), stand.Z()},
		{stand.X() - 1, stand.Y(), stand.Z()},
		{stand.X(), stand.Y(), stand.Z() + 1},
		{stand.X(), stand.Y(), stand.Z() - 1},
	}
	for _, c := range columns {
		if kind := m.fall(c); kind != "" {
			return kind
		}
	}
	return ""
}

// fall says what is wrong with falling from c. A drop whose end is not seen,
// for want of a loaded cell or of depth, is not taken to be safe.
func (m *MineShaft) fall(c protocol.BlockPos) string {
	for range maxDropScan {
		name, known := m.world.Block(c)
		switch {
		case !known:
			return "unknown"
		case liquidKind(name) == "lava":
			return "lava"
		case !path.Passable(name) && !fallsThrough(name):
			return ""
		}
		c = up(c, -1)
	}
	return "deep"
}

// fallsThrough names blocks a path never enters, or counts as solid, that will
// not stop a body falling into them.
func fallsThrough(name string) bool {
	switch name {
	case "web", "ladder", "fire", "soul_fire", "hanging_roots", "spore_blossom",
		"cave_vines", "cave_vines_body_with_berries", "cave_vines_head_with_berries",
		"weeping_vines", "twisting_vines", "sculk_vein", "brown_mushroom", "red_mushroom",
		"pointed_dripstone":
		return true
	}
	return false
}

// bridgeBlocks are the blocks a unit may spend on a missing floor, best
// first. Falling blocks are left out: sand would drop out from under the step.
var bridgeBlocks = []string{"cobblestone", "dirt", "stone", "cobbled_deepslate", "andesite", "diorite", "granite", "netherrack"}

// bridgeBlock picks the block to fill a floor with from the inventory.
func bridgeBlock(s belief.Snapshot) (string, bool) {
	for _, name := range bridgeBlocks {
		if count(s, name) > 0 {
			return name, true
		}
	}
	return "", false
}

// keep is how many of an item stay with the unit when it deposits: what it
// started with, and for cobblestone at least the bridging reserve.
func (m *MineShaft) keep(name string) int {
	n := m.base[name]
	// Filler beyond the reserve is what an earlier dive left in the bag.
	if inventory.IsFiller(name) {
		n = min(n, m.pol.KeepFiller)
	}
	if name == "cobblestone" {
		n = max(n, bridgeReserve)
	}
	return n
}

// arm waits for the pickaxe and the entrance's ground, which arrive a little
// after a unit joins or respawns, instead of failing the task for it.
func (m *MineShaft) arm(a Actuator) outcome {
	_, _, armed := bestPickaxe(m.self(), 0)
	_, here := m.world.Block(m.spec.Entrance)
	_, below := m.world.Block(up(m.spec.Entrance, -1))
	if armed && here && below {
		m.waited, m.phase = 0, shStock
		return next
	}
	if m.waited++; m.waited >= armWait {
		if !armed {
			return m.failed(a, errors.New("no pickaxe in inventory"))
		}
		m.waited, m.phase = 0, shStock
		return next
	}
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

// Waiting says why a climb is holding off.
func (m *MineShaft) Waiting() (string, bool) {
	if m.cl == nil {
		return "", false
	}
	return m.cl.waiting, m.cl.waiting != ""
}

// climb pillars the unit up until a walking path to its goal exists, then
// goes back to what it was doing.
func (m *MineShaft) climb(a Actuator) outcome {
	done, err := m.cl.step(a)
	switch {
	case err != nil:
		return m.failed(a, fmt.Errorf("climbing out of a trap: %w", err))
	case done:
		m.cl, m.selected, m.phase = nil, false, m.climbThen
		return next
	}
	return outcome{st: Running}
}

// stock tops the bridging reserve up from the deposit chest. A chest that is
// empty or cannot be opened does not stop the shaft: it only matters if a
// floor turns out to be missing.
func (m *MineShaft) stock(ctx context.Context, a Actuator) outcome {
	if m.sub == nil {
		short := bridgeReserve - count(m.self(), "cobblestone")
		if short <= 0 {
			m.phase = shEntrance
			return next
		}
		m.sub = NewWithdrawChest(m.world, m.self, m.spec.Chest, map[string]int{"cobblestone": short}, WithLogger(m.log))
	}
	st, err := m.sub.Step(ctx, a)
	switch st {
	case Failed:
		m.emit("mine_restock_failed", map[string]any{"error": fmt.Sprint(err)})
		fallthrough
	case Done:
		m.sub, m.phase = nil, shEntrance
		return next
	}
	return outcome{st: Running}
}

// startBridge fills the floor cell, or, with nothing to fill it with, ends the
// heading saying so.
func (m *MineShaft) startBridge(floor protocol.BlockPos, then shaftPhase) outcome {
	item, ok := bridgeBlock(m.self())
	if !ok {
		if then == shSeg {
			return m.abort("void floor, out of blocks to bridge it")
		}
		return outcome{st: Failed, err: errors.New("a stair floor is missing and the unit is out of blocks to bridge it")}
	}
	m.bridgeAt, m.bridgeThen, m.phase = floor, then, shBridge
	m.anchors = false
	m.sub = NewPlaceBlock(m.world, m.self, floor, item, WithLogger(m.log))
	return next
}

func (m *MineShaft) bridge(ctx context.Context, a Actuator) outcome {
	// A floor mended from below is level with the unit's feet, and the server
	// refuses a block placed into its body: it first steps onto the far side.
	floor := m.bridgeAt
	if feet := a.Pose().Feet; !m.anchors && int32(math.Floor(float64(feet.Y()))) == floor.Y() && overlaps(feet, floor) {
		if m.nav == nil {
			dir := m.spec.Dir
			m.nav = newNavigator(m.world, protocol.BlockPos{floor.X() + dir[0], floor.Y(), floor.Z() + dir[1]}, asideSlack)
		}
		st, err := m.nav.step(a)
		var te tickError
		if errors.As(err, &te) {
			return m.failed(a, te.err)
		}
		if st == Running {
			return outcome{st: Running}
		}
		m.nav = nil
	}
	st, err := m.sub.Step(ctx, a)
	switch st {
	case Failed:
		m.sub = nil
		if errors.Is(err, act.ErrNoSupport) && m.anchor() {
			return next
		}
		if m.bridgeThen == shSeg {
			return m.abort("void floor, bridge failed")
		}
		return m.failed(a, fmt.Errorf("bridging a missing stair floor: %w", err))
	case Done:
		if m.anchors {
			// The block the floor stands against is down; now the floor itself.
			m.anchored = m.bridgeAt
			return m.startBridge(m.bridgeAt, m.bridgeThen)
		}
		m.sub, m.phase, m.selected = nil, m.bridgeThen, false
		m.emit("mine_bridge", map[string]any{"step": m.si})
		return next
	}
	return outcome{st: Running}
}

// anchor starts placing a block for a floor over open air to stand against,
// which is how a stair is built out across a hole of any width. From above the
// block hangs under the step behind; from below it goes under the floor itself,
// beside the step in front.
func (m *MineShaft) anchor() bool {
	item, ok := bridgeBlock(m.self())
	if !ok || m.anchors || m.anchored == m.bridgeAt {
		return false
	}
	floor, dir := m.bridgeAt, m.spec.Dir
	behind := protocol.BlockPos{floor.X() - dir[0], floor.Y(), floor.Z() - dir[1]}
	ahead := protocol.BlockPos{floor.X() + dir[0], floor.Y() - 1, floor.Z() + dir[1]}
	var cell protocol.BlockPos
	switch {
	case m.openAt(behind) && !m.passableAt(up(behind, 1)):
		cell = behind
	case m.openAt(up(floor, -1)) && !m.passableAt(ahead):
		cell = up(floor, -1)
	default:
		return false
	}
	m.anchors = true
	m.sub = NewPlaceBlock(m.world, m.self, cell, item, WithLogger(m.log))
	return true
}

// overlaps says the unit's body reaches into the column of a cell.
func overlaps(feet mgl32.Vec3, c protocol.BlockPos) bool {
	const clear = 0.8 // half a cell plus half the body's width
	return math.Abs(float64(feet.X())-float64(c.X())-0.5) < clear && math.Abs(float64(feet.Z())-float64(c.Z())-0.5) < clear
}

// firstVoid is the index of the deepest dug stair step whose floor is missing,
// or -1. The deepest is mended first: it is the one nearest a unit at the
// bottom, and each mended step makes the next one reachable.
func (m *MineShaft) firstVoid() int {
	steps := stairSteps(m.spec)
	// A shaft given up part way has holes past where the unit got, which
	// nothing needs to cross and which must not fail the climb out.
	if m.stepsDone > 0 {
		steps = steps[:m.stepsDone]
	}
	for i := len(steps) - 1; i >= 0; i-- {
		st := steps[i]
		if !m.passableAt(st.stand) || !m.passableAt(up(st.stand, 1)) {
			continue
		}
		if m.floor(st.stand) == "void" {
			return i
		}
	}
	return -1
}

func (m *MineShaft) passableAt(c protocol.BlockPos) bool {
	name, known := m.world.Block(c)
	return known && path.Passable(name)
}

// openAt says a block can be placed in the cell, which a plant that is walked
// through still refuses.
func (m *MineShaft) openAt(c protocol.BlockPos) bool {
	name, known := m.world.Block(c)
	return known && path.Passable(name) && !shape.Plant(name)
}

// mend fills the stair's missing floors one at a time, then goes on with
// whatever the unit was about to do.
func (m *MineShaft) mend() outcome {
	i := m.firstVoid()
	if i < 0 {
		m.phase = m.mendThen
		if m.phase == shMend {
			m.phase = shReturn
		}
		return next
	}
	return m.startBridge(up(stairSteps(m.spec)[i].stand, -1), shMend)
}

// hotbarTool finds the best stack of a tool on the hotbar, the only place the
// server lets the unit select from.
func hotbarTool(s belief.Snapshot, tool string) (belief.Item, bool) {
	return inventory.BestTool(s.Inventory, tool, true)
}
