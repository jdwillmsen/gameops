package skill

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	defaultRadius = 24
	mineReach     = 4.5
	// The unit counts as arrived within this distance of a stand cell, so a
	// cell is only a candidate if the block is in reach with that much slack.
	arriveSlack = 0.75
	// A healthy server finishes a wooden-pickaxe stone break in 23 ticks. The
	// cap is far above that because a loaded server runs its ticks slower than
	// the unit sends inputs, and a break that is only late must not fail.
	breakTicks = 200
	// Least wait for a drop after the block went; the time the break itself
	// took is added, as it measures how slowly this server is running.
	pickupTicks = 40
	maxMisses   = 3
	// A chancy block drops its item rarely, so most breaks bring nothing. The
	// drop is on the ground within a few ticks or not at all, so the wait for
	// it is short: 40 ticks per empty leaf would make a sapling take minutes.
	chancyPickupTicks = 24
	// Consecutive empty breaks tolerated for a chancy block. A sapling drops
	// about 1 break in 20, so 120 misses in a row happens about 1 time in 500.
	ChancyMisses = 120
	maxWalkFails = 12
	maxCandidate = 64
	// A drop is collected within 1.5 blocks; stay well inside it.
	pickupStand = 0.4
	// A thrown drop slides to the far side of its cell, 0.375 from the middle,
	// and is collected only within 1.425 of the unit along each axis. Waiting
	// this close to the middle keeps the whole cell in reach.
	dropGap = 0.95
	// Further than this the unit did not get beside the drop, and walking
	// straight at it could leave the floor.
	maxLeanGap = 1.6
	// How often the way of that step is checked, and how far past its end, which
	// momentum carries the unit.
	leanSample  = 0.1
	leanSlide   = 0.25
	hotbarSlots = 9
)

type minePhase int

const (
	mFind minePhase = iota
	mWalk
	mBreak
	mPickup
	mSeek
	mAwait
	mSearch
	mReturn
)

// maxSeekRounds is how many times in a row a seeking Mine may look further
// afield without breaking a block in between before it gives up.
const maxSeekRounds = 4

// Mine collects an item by breaking the nearest reachable block of a kind.
type Mine struct {
	world  path.Blocks
	self   func() belief.Snapshot
	block  string
	item   string
	tool   string
	qty    int
	radius int
	area   *Area
	seek   *seeker

	started  bool
	baseline int
	have     int
	phase    minePhase

	target    protocol.BlockPos
	skip      map[protocol.BlockPos]bool
	walkFails int
	nav       *navigator
	// Set while leaves stand between the unit and the drop it is going for.
	leaves *leafWay
	// Ticks spent waiting for chunks since the last block broke.
	chunkWait int
	// spot is the cell on the ground the unit last broke a block from.
	// returned and returnSpent keep the walk back to the work from repeating
	// until a block breaks again.
	spot        *protocol.BlockPos
	returned    bool
	returnSpent int
	walkLogged  bool
	// The search for somewhere to work from, the cell being walked to and
	// those that could not be.
	search *workSearch
	dest   protocol.BlockPos
	tried  []protocol.BlockPos
	// climb is how high the unit can raise itself to reach a block.
	climb int32
	// nearest is how far along the ground the closest block the last find saw
	// lay, and unseen whether chunks were missing then.
	nearest float32
	unseen  bool
	// why is the reason no block could be reached, when a walk back or its
	// search has told; quietNoSource leaves logging it to whoever uses the
	// Mine, which may carry on without one.
	why           string
	quietNoSource bool

	// hold keeps the unit where it stands: only blocks already in reach are
	// broken, drops are left, and progress is not judged. Fell uses it from a
	// pillar, where walking to a drop would mean leaving.
	hold   bool
	felled []protocol.BlockPos
	// cut lists the blocks the skill broke, in order, for a caller that wants
	// to know where they stood.
	cut []protocol.BlockPos
	// minTier is the lowest pickaxe tier that harvests the block; below it a
	// break drops nothing.
	minTier int
	// bare breaks by hand when no tool of the kind is held, for a block that
	// drops its item to any hand.
	bare bool
	// upkept says something else keeps the unit in tools: a slot whose tool
	// is gone is chosen again, and a missing one is left for it to supply.
	upkept bool
	// Blocks broken from the ground, whose drops may still be on their way.
	broken int

	selected bool
	held     belief.Item
	// Ticks stood waiting for a tool in place of one that broke.
	awaited      int
	breakStarted bool
	// A Start is outstanding: the server is still timing a break that has not
	// finished. Once the block is gone there is nothing left to abort.
	sessionOpen bool
	waited      int
	// Inputs the last finished break took.
	lastBreak int
	misses    int
	pickInit  bool
	// missLimit and pickupWait are the misses tolerated and the wait for a
	// drop; Chancy loosens the first and shortens the second.
	missLimit  int
	pickupWait int

	log   Logger
	drops DropSource
	watch dropWatch
}

// Area is an inclusive box of blocks.
type Area struct{ Min, Max protocol.BlockPos }

func (a Area) contains(b protocol.BlockPos) bool {
	return b.X() >= a.Min.X() && b.X() <= a.Max.X() &&
		b.Y() >= a.Min.Y() && b.Y() <= a.Max.Y() &&
		b.Z() >= a.Min.Z() && b.Z() <= a.Max.Z()
}

// MineOption configures a Mine.
type MineOption func(*Mine)

// InArea limits the blocks the skill will break to those inside the box, so a
// misplaced unit cannot dig up anything outside the area it was given.
func InArea(a Area) MineOption { return func(m *Mine) { m.area = &a } }

// seeker is the search a Mine falls back on when nothing is in reach.
type seeker struct {
	box    Area
	accept *Area
	rounds int
	ex     *Explore
}

// Seeking makes a Mine that finds no block it can reach look further, as
// Explore does, instead of giving up: it walks the box for one it can stand
// beside, skipping those it already found out of reach, and carries on. accept
// confines which sightings count and may be nil.
func Seeking(box Area, accept *Area) MineOption {
	return func(m *Mine) { m.seek = &seeker{box: box, accept: accept} }
}

// Chancy marks a block whose item drops rarely, like a sapling from leaves:
// up to maxMisses breaks in a row may bring nothing before the skill gives up,
// and each waits only briefly for a drop to show.
func Chancy(maxMisses int) MineOption {
	return func(m *Mine) { m.missLimit, m.pickupWait = maxMisses, chancyPickupTicks }
}

// NeedTier says the block drops its item only to a pickaxe of at least this
// tier (see pickaxeTier): 1 for iron ore, 2 for diamond ore. The skill then
// holds the best pickaxe it has and refuses to start with a weaker one.
func NeedTier(tier int) MineOption { return func(m *Mine) { m.minTier = tier } }

// NewMineBlock breaks blocks until qty more of item are in the inventory.
// tool is a name suffix: "pickaxe" matches any "*_pickaxe". A radius of zero
// or less means 24.
func NewMineBlock(world path.Blocks, self func() belief.Snapshot, block, item, tool string, qty, radius int) Skill {
	return NewMineBlockWith(world, self, block, item, tool, qty, radius)
}

// NewMineBlockWith is NewMineBlock with options.
func NewMineBlockWith(world path.Blocks, self func() belief.Snapshot, block, item, tool string, qty, radius int, opts ...MineOption) Skill {
	if radius <= 0 {
		radius = defaultRadius
	}
	m := &Mine{world: world, self: self, block: block, item: item, tool: tool, qty: qty, radius: radius, skip: map[protocol.BlockPos]bool{},
		missLimit: maxMisses, pickupWait: pickupTicks}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (m *Mine) Name() string { return "mine_block" }

// Cut lists the blocks the skill has broken, in order.
func (m *Mine) Cut() []protocol.BlockPos { return append([]protocol.BlockPos(nil), m.cut...) }

// toolStack finds a matching stack on the hotbar, the only place the server
// lets the unit select from.
func (m *Mine) toolStack(s belief.Snapshot) (belief.Item, bool) {
	if m.tool != "pickaxe" {
		return toolToUseUp(s, m.tool)
	}
	it, tier, ok := bestPickaxe(s, m.minTier)
	return it, ok && tier >= m.minTier
}

// toolToUseUp is the hotbar stack to dig with: a plain one before a named or
// enchanted one, then the best, but of several of that item the most worn. Left
// beside a newer one a worn tool would never break, and worn ones would fill
// the hotbar.
func toolToUseUp(s belief.Snapshot, kind string) (belief.Item, bool) {
	var plain []belief.Item
	for _, it := range s.Inventory {
		if !inventory.Special(it.Wire) {
			plain = append(plain, it)
		}
	}
	from := plain
	best, ok := inventory.BestTool(from, kind, true)
	if !ok {
		from = s.Inventory
		best, ok = inventory.BestTool(from, kind, true)
	}
	for _, it := range from {
		if ok && it.Slot < hotbarSlots && it.Count > 0 && it.Name == best.Name && wearLeft(it) < wearLeft(best) {
			best = it
		}
	}
	return best, ok
}

// Resume goes back to finding a block. Where the unit stands and what it holds
// may have changed, but the baseline, the blocks ruled out and the misses
// stay: they are what the skill has learned.
func (m *Mine) Resume() {
	if m.phase == mSeek && m.seek != nil && m.seek.ex != nil {
		m.seek.ex.Resume()
		m.nav, m.breakStarted, m.sessionOpen, m.selected = nil, false, false, false
		return
	}
	m.phase, m.nav, m.leaves, m.target = mFind, nil, nil, protocol.BlockPos{}
	m.breakStarted, m.sessionOpen, m.selected = false, false, false
	// The wait for a pickaxe in place of one that broke is kept: a fight
	// must not start those seconds again.
	m.waited, m.pickInit = 0, false
	// A fight that carried the unit off again is a new loss. The walking
	// budget and the cells that could not be reached are kept.
	m.returned, m.search = false, nil
}

// noTool is the failure of a unit with nothing to break the block with.
func (m *Mine) noTool() error {
	if m.minTier > 0 {
		return fmt.Errorf("no %s or better in inventory", pickaxeOfTier(m.minTier))
	}
	return fmt.Errorf("no %s in inventory", m.tool)
}

func (m *Mine) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if m.tool == "" || m.bare {
		return nil
	}
	if _, ok := m.toolStack(s); !ok {
		return m.noTool()
	}
	return nil
}

// outcome is what a phase decided: another phase to run in this same step
// because it sent no input, or the step's result.
type outcome struct {
	st    Status
	err   error
	again bool
}

var next = outcome{again: true}

func (m *Mine) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return m.fail(a, err)
	}
	snap := m.self()
	if err := overworld(snap); err != nil {
		return m.fail(a, err)
	}
	have := count(snap, m.item)
	if !m.started {
		m.started, m.baseline, m.have = true, have, have
	}
	if !m.hold && have-m.baseline >= m.qty {
		return Done, nil
	}

	for {
		p := a.Pose()
		var o outcome
		switch m.phase {
		case mFind:
			o = m.find(a, p)
		case mWalk:
			o = m.walk(a)
		case mBreak:
			o = m.breakStep(a, snap, p)
		case mPickup:
			o = m.pickupStep(a, have, p)
		case mSeek:
			o = m.seekStep(ctx, a)
		case mAwait:
			o = m.awaitStep(a)
		case mSearch:
			o = m.searchStep(a)
		case mReturn:
			o = m.returnStep(a)
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

// noneSeen stands for the distance to a block when there is none.
const noneSeen = math.MaxFloat32

// noSourceError says no block of the kind can be reached from anywhere the
// unit can stand.
type noSourceError struct{ msg string }

func (e noSourceError) Error() string { return e.msg }

func (m *Mine) noSource(p act.Pose) error {
	msg := fmt.Sprintf("no reachable %s within %d blocks", m.block, m.radius)
	if m.area != nil {
		msg = fmt.Sprintf("no reachable %s in the area", m.block)
	}
	if !m.hold && m.unloaded(p) {
		msg += chunksMissing
	}
	return noSourceError{msg}
}

// fail ends the skill, aborting a break that is still in progress first. The
// abort rides one last input.
func (m *Mine) fail(a Actuator, err error) (Status, error) {
	m.leaves.abort(a)
	if m.sessionOpen {
		m.sessionOpen = false
		p := a.Pose()
		_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: m.target, Phase: act.BreakAbort}})
	}
	return Failed, err
}

// candidates lists the blocks of the kind within the radius that the skill
// may break, nearest first, leaving out those it ruled out unless asked.
func (m *Mine) candidates(p act.Pose, withSkipped bool) []protocol.BlockPos {
	feet := cellOf(p.Feet)
	r := m.radius
	var cands []protocol.BlockPos
	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				if dx*dx+dy*dy+dz*dz > r*r {
					continue
				}
				b := protocol.BlockPos{feet.X() + int32(dx), feet.Y() + int32(dy), feet.Z() + int32(dz)}
				if name, known := m.world.Block(b); known && name == m.block && (withSkipped || !m.skip[b]) && (m.area == nil || m.area.contains(b)) {
					cands = append(cands, b)
				}
			}
		}
	}
	d2 := func(b protocol.BlockPos) float32 { return centre(b).Sub(p.Feet).LenSqr() }
	sort.SliceStable(cands, func(i, j int) bool { return d2(cands[i]) < d2(cands[j]) })
	return cands
}

// find picks the nearest block that can be broken from somewhere standable,
// and sets up the walk there if the unit is not already in reach.
func (m *Mine) find(a Actuator, p act.Pose) outcome {
	// Breaking for a drop that cannot be carried only litters the ground.
	if !m.hold && roomFor(m.self(), m.item) == 0 {
		return m.failed(a, ErrInventoryFull)
	}
	feet := cellOf(p.Feet)
	cands := m.candidates(p, m.hold)

	m.nearest = noneSeen
	if len(cands) > 0 {
		c := centre(cands[0]).Sub(p.Feet)
		m.nearest = float32(math.Hypot(float64(c.X()), float64(c.Z())))
	}

	under := protocol.BlockPos{feet.X(), feet.Y() - 1, feet.Z()}
	for i, b := range cands {
		if i >= maxCandidate {
			break
		}
		// Breaking the floor the unit stands on drops it.
		if b == under {
			continue
		}
		if centre(b).Sub(eyeOf(p.Feet)).Len() <= mineReach {
			m.aim(b, mBreak)
			return next
		}
		if m.hold {
			continue
		}
		if stand, ok := m.standCell(b, p.Feet); ok {
			m.aim(b, mWalk)
			m.nav = newNavigator(m.world, stand, arriveSlack)
			return next
		}
	}
	return m.noReach(a, p)
}

// noReach is what a Mine does when no block of its kind can be reached from
// where it stands: fail, or, when it was given a search box, look further.
func (m *Mine) noReach(a Actuator, p act.Pose) outcome {
	// A unit that has just joined has not been told about the ground around it.
	if !m.hold && m.chunkWait < chunkWaitTicks && m.unloaded(p) {
		m.phase, m.nav = mAwait, nil
		return next
	}
	if m.startReturn() {
		return next
	}
	if m.seek == nil || m.hold || m.seek.rounds >= maxSeekRounds {
		m.unseen = !m.hold && m.unloaded(p)
		if !m.quietNoSource {
			m.logNoSource(0)
		}
		return m.failed(a, m.noSource(p))
	}
	m.seek.rounds++
	tried := map[protocol.BlockPos]bool{}
	for _, b := range m.candidates(p, true) {
		tried[b] = true
	}
	m.seek.ex = newExplore(m.world, m.self, m.block, m.seek.box, m.seek.accept, tried)
	// The wait already spent here is not spent again out there.
	m.seek.ex.chunkWait = m.chunkWait
	m.phase, m.nav = mSeek, nil
	return next
}

func (m *Mine) seekStep(ctx context.Context, a Actuator) outcome {
	st, err := m.seek.ex.Step(ctx, a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		m.seek.ex = nil
		m.walkFails, m.phase = 0, mFind
		return next
	}
	m.seek.ex = nil
	return m.failed(a, err)
}

func (m *Mine) aim(b protocol.BlockPos, phase minePhase) {
	m.target, m.phase = b, phase
	m.breakStarted, m.waited, m.pickInit = false, 0, false
	m.watch = dropWatch{}
}

// Stop releases the server's break session when the skill is abandoned.
func (m *Mine) Stop(a Actuator) { _, _ = m.fail(a, nil) }

func (m *Mine) failed(a Actuator, err error) outcome {
	st, err := m.fail(a, err)
	return outcome{st: st, err: err}
}

func (m *Mine) walk(a Actuator) outcome {
	st, err := m.nav.step(a)
	var te tickError
	if errors.As(err, &te) {
		return m.failed(a, te.err)
	}
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		m.phase = mBreak
	default:
		// An unreachable block is not a failed skill; another may be reachable.
		m.skip[m.target] = true
		if m.walkFails++; m.walkFails >= maxWalkFails {
			return m.noReach(a, a.Pose())
		}
		m.phase = mFind
	}
	return next
}

// standCell finds the standable cell nearest the unit from which a block is in
// reach, never the cell above the block itself.
func (m *Mine) standCell(b protocol.BlockPos, from mgl32.Vec3) (protocol.BlockPos, bool) {
	best, bestD, found := protocol.BlockPos{}, float32(math.MaxFloat32), false
	const span = 4
	for dx := int32(-span); dx <= span; dx++ {
		for dy := int32(-span); dy <= span; dy++ {
			for dz := int32(-span); dz <= span; dz++ {
				c := protocol.BlockPos{b.X() + dx, b.Y() + dy, b.Z() + dz}
				if c.X() == b.X() && c.Z() == b.Z() && c.Y()-1 == b.Y() {
					continue
				}
				if centre(b).Sub(standEye(c)).Len() > mineReach-arriveSlack || !path.Standable(m.world, c) {
					continue
				}
				if d := centre(c).Sub(from).LenSqr(); d < bestD {
					best, bestD, found = c, d, true
				}
			}
		}
	}
	return best, found
}

func (m *Mine) breakStep(a Actuator, snap belief.Snapshot, p act.Pose) outcome {
	if name, known := m.world.Block(m.target); known && name != m.block {
		m.sessionOpen = false
		m.lastBreak, m.chunkWait = m.waited, 0
		if m.breakStarted {
			m.cut = append(m.cut, m.target)
			m.foundWork()
			if !m.hold {
				feet := cellOf(p.Feet)
				m.spot = &feet
			}
			if m.seek != nil {
				m.seek.rounds = 0
			}
		}
		if m.hold {
			m.phase = mFind
			return next
		}
		m.broken++
		m.phase, m.waited, m.pickInit = mPickup, 0, false
		return next
	}
	yaw, pitch := lookAt(eyeOf(p.Feet), centre(m.target))
	in := act.Input{Yaw: yaw, Pitch: pitch}
	if !m.breakStarted {
		// A tool that wore out leaves its slot empty, and another one held
		// elsewhere has to be picked up in its place.
		if m.selected && !stillHeld(snap, m.held) {
			// Without upkeep an axe or shovel with no successor leaves the unit
			// working on by hand, which a pickaxe's blocks do not allow.
			if _, ok := m.toolStack(snap); ok || m.upkept || m.tool == "pickaxe" {
				m.selected = false
			}
		}
		if m.tool != "" && !m.selected {
			tool, ok := m.toolStack(snap)
			switch {
			case ok:
				if err := a.SelectHotbar(tool.Slot, tool); err != nil {
					return m.failed(a, err)
				}
				m.selected, m.held, m.awaited = true, tool, 0
			case m.upkept && !m.bare && !carries(snap, m.tool):
				m.phase = mFind
				return outcome{st: Running}
			// Only a tool this task was using is waited for: a unit that came
			// without one has nothing to say another is on its way.
			case !m.bare && !m.upkept && m.held.Name != "" && m.awaited < toolWait:
				m.awaited++
				if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
					return m.failed(a, err)
				}
				return outcome{st: Running}
			case !m.bare:
				return m.failed(a, fmt.Errorf("no %s in inventory", m.tool))
			}
		}
		m.breakStarted, m.sessionOpen = true, true
		m.startWatch()
		if m.hold {
			// Noted at the start: a fight can end the skill's step after the
			// block has gone and before it sees so.
			m.felled = append(m.felled, m.target)
		}
		in.Break = &act.BreakAction{Pos: m.target, Face: faceToward(m.target, eyeOf(p.Feet)), Phase: act.BreakStart}
	} else if m.waited++; m.waited > breakTicks {
		return m.failed(a, errors.New("block did not break"))
	}
	if err := a.Tick(in); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

// carries says a tool of the kind is on the hotbar, whatever its tier.
func carries(s belief.Snapshot, kind string) bool {
	_, ok := hotbarTool(s, kind)
	return ok
}

// stillHeld says whether the stack selected earlier is still in its slot.
func stillHeld(s belief.Snapshot, held belief.Item) bool {
	for _, it := range s.Inventory {
		if it.Slot == held.Slot {
			return it.Name == held.Name && it.Count > 0
		}
	}
	return false
}

// pickupStep waits for the inventory to show the drop. Progress is counted
// from the inventory because a break can succeed with nothing collected: a
// full inventory, a drop out of reach or the wrong tool.
func (m *Mine) pickupStep(a Actuator, have int, p act.Pose) outcome {
	if have > m.have {
		m.leaves.abort(a)
		m.leaves = nil
		m.have, m.misses = have, 0
		if m.have-m.baseline >= m.qty {
			return outcome{st: Done}
		}
		m.phase = mFind
		return next
	}
	if m.waited >= m.pickupWait+m.lastBreak {
		now := m.self()
		if count(now, m.item) > have {
			// The drop arrived since this step looked.
			return next
		}
		if roomFor(now, m.item) == 0 {
			return m.failed(a, ErrInventoryFull)
		}
		m.misses++
		m.logMiss(p)
		if m.misses >= m.missLimit {
			return m.failed(a, fmt.Errorf("no pickup after %d breaks", m.missLimit))
		}
		m.phase = mFind
		return next
	}
	m.watchDrops()
	if !m.pickInit {
		m.pickInit = true
		m.nav = nil
		// The drop is collected only within 1.5 blocks, and a block with
		// another above it cannot be stood in, so stand on the nearest
		// cell beside the drop instead.
		if cell, ok := m.pickupCell(p); ok {
			m.nav = newNavigator(m.world, cell, pickupStand)
		} else {
			m.leaves = m.openLeafWay(p)
		}
	}
	// Clearing the way is not part of the wait for the drop.
	if w := m.leaves; w != nil {
		done, err := w.step(m, a, p)
		var te tickError
		switch {
		case errors.As(err, &te):
			return m.failed(a, te.err)
		case err != nil:
			// The drop stays where it is and counts as a miss.
			w.abort(a)
			m.leaves = nil
		case done:
			m.leaves, m.nav = nil, newNavigator(m.world, w.to, pickupStand)
		default:
			return outcome{st: Running}
		}
	}
	m.waited++
	if m.nav != nil {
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
	if err := a.Tick(m.lean(a.Pose())); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

// lean is the input a unit waits for a drop with: a step towards the drop's
// cell while part of that cell is out of reach, taken only over floor at the
// unit's own level.
func (m *Mine) lean(p act.Pose) act.Input {
	in := act.Input{Yaw: p.Yaw, Pitch: p.Pitch}
	rest := m.dropRest()
	c := centre(rest)
	dx, dz := float64(c.X()-p.Feet.X()), float64(c.Z()-p.Feet.Z())
	gap := max(math.Abs(dx), math.Abs(dz))
	if p.OnGround && gap > dropGap && gap <= maxLeanGap && m.floorTowards(p.Feet, c, 1-dropGap/gap) {
		in.Forward, in.Yaw = 1, float32(math.Atan2(-dx, dz)*180/math.Pi)
	}
	return in
}

// floorTowards says the unit can walk the fraction t of the way to a point,
// and slide on a little, with floor under it at its own level all the way and
// nothing harmful in its body.
func (m *Mine) floorTowards(feet, to mgl32.Vec3, t float64) bool {
	way := mgl32.Vec3{to.X() - feet.X(), 0, to.Z() - feet.Z()}
	length := float64(way.Len())
	end := t*length + leanSlide
	for d := 0.0; ; d += leanSample {
		at := feet.Add(way.Mul(float32(min(d, end) / length)))
		y, ok := path.Footing(m.world, cellOf(at))
		if !ok || math.Abs(float64(y-feet.Y())) > levelSlack || path.Caught(m.world, at.X(), at.Y(), at.Z()) {
			return false
		}
		if d >= end {
			return true
		}
	}
}

// maxDropFall bounds the search for where a drop lands; a mined area is a few
// blocks deep.
const maxDropFall = 8

// dropRest is the cell a drop from the target comes to rest in.
func (m *Mine) dropRest() protocol.BlockPos { return dropRestAt(m.world, m.target) }

// dropRestAt is the cell a drop from a broken block comes to rest in. It falls
// straight down through open cells, so a block mined over a hole drops its item
// to the bottom of the hole, not into the cell it left.
func dropRestAt(world path.Blocks, from protocol.BlockPos) protocol.BlockPos {
	c := from
	for i := 0; i < maxDropFall; i++ {
		below := protocol.BlockPos{c.X(), c.Y() - 1, c.Z()}
		if name, known := world.Block(below); !known || !path.Passable(name) {
			break
		}
		c = below
	}
	return c
}

// pickupCell finds the standable cell nearest the drop, within one block of
// it, or none if the unit is already close enough, in height as well, to
// collect it.
func (m *Mine) pickupCell(p act.Pose) (protocol.BlockPos, bool) {
	return pickupCellAt(m.world, m.dropRest(), p)
}

// collectable says the unit can come by a drop at rest: it is within range of
// where the unit stands or there is a cell beside it to stand on. A drop in a
// pocket with no headroom, two cells into a wall, is neither.
func collectable(world path.Blocks, rest protocol.BlockPos, p act.Pose) bool {
	if _, ok := pickupCellAt(world, rest, p); ok {
		return true
	}
	drop := centre(rest)
	return math.Hypot(float64(drop.X()-p.Feet.X()), float64(drop.Z()-p.Feet.Z())) <= pickupStand+0.5 &&
		math.Abs(float64(p.Feet.Y())-float64(rest.Y())) <= 1
}

// pickupCellAt is pickupCell for a drop at rest.
func pickupCellAt(world path.Blocks, rest protocol.BlockPos, p act.Pose) (protocol.BlockPos, bool) {
	drop := centre(rest)
	near := func(c mgl32.Vec3) float64 {
		return math.Hypot(float64(drop.X()-c.X()), float64(drop.Z()-c.Z()))
	}
	if near(p.Feet) <= pickupStand+0.5 && math.Abs(float64(p.Feet.Y())-float64(rest.Y())) <= 1 {
		return protocol.BlockPos{}, false
	}
	best, bestD, found := protocol.BlockPos{}, math.MaxFloat64, false
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-1); dy <= 1; dy++ {
			for dz := int32(-1); dz <= 1; dz++ {
				c := protocol.BlockPos{rest.X() + dx, rest.Y() + dy, rest.Z() + dz}
				if d := near(centre(c)); d <= 1.0+1e-6 && d < bestD && path.Standable(world, c) {
					best, bestD, found = c, d, true
				}
			}
		}
	}
	return best, found
}
