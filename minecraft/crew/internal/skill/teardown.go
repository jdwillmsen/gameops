package skill

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

const (
	// scaffoldReach keeps a little inside the server's reach, so a break is
	// never asked from where it would be refused.
	scaffoldReach = placeReach - 0.1
	// standBelow is how far under a block the ground it is broken from may
	// lie; no pillar is built taller than can be taken down from there.
	standBelow = 6
	// standAbove lets a block down a hole be broken from the rim.
	standAbove = 3
	// leavesTicks is how long a blocked cleanup trusts what it judged.
	leavesTicks = 20
	standAside  = 4
	// tripBeyond is how near, over the ground, a hop-wise walk brings the unit
	// before an ordinary path takes over.
	tripBeyond = 8
	// stallTicks is a minute, well past the longest a cleanup stands still for
	// a slow break, a chest visit or a late chunk.
	stallTicks = 1200
	// stallMove is further than a jump rises, so a unit hopping in place has
	// not moved.
	stallMove = 1.5
)

var errCleanupStalled = errors.New("cleanup stalled")

// Teardown takes down the blocks the journal records, highest first. A block
// is broken only while the world still shows what was recorded there; anything
// else is forgotten and left alone.
type Teardown struct {
	world   path.Blocks
	self    func() belief.Snapshot
	journal *scaffold.Journal

	removed int
	cur     scaffold.Block
	busy    bool
	cb      cellBreak
	nav     *navigator
	// again climbs back to a block left too high to reach from the ground.
	again *reclimb
	// trip crosses ground too wide for one path search.
	trip   Skill
	waited int
	// stuck counts the ticks in which no way to the block was found.
	stuck int
	// begin runs once, on the first step, so that it takes its turn among the
	// tasks and never happens for one that was refused.
	begin func() error
	// ignore holds blocks already known to be stuck, which are not this run's
	// to report.
	ignore map[scaffold.Block]bool
	// every takes down the pillars left behind however far off they are.
	every bool
	// from is where the cleanup started, which a unit that went to a pillar
	// left behind is walked back to.
	from     *protocol.BlockPos
	away     bool
	homeward *navigator
	// leaves remembers, for the block in hand, which cells can be left again.
	leaves map[protocol.BlockPos]bool
	// left holds the blocks this run could not get to.
	left map[scaffold.Block]bool
	// still counts the ticks since the unit last moved or the record last
	// changed, anchor and mark being where those then stood.
	still  int
	anchor mgl32.Vec3
	mark   [3]int
	log    Logger
}

// NewTeardown removes what the journal records in the unit's dimension.
func NewTeardown(world path.Blocks, self func() belief.Snapshot, journal *scaffold.Journal, opts ...Option) *Teardown {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Teardown{world: world, self: self, journal: journal, left: map[scaffold.Block]bool{}, log: o.log}
}

// reclimb is a helper pillar beside a block, built by a unit that is no longer
// on the pillar that block is part of.
type reclimb struct {
	base   protocol.BlockPos
	height int
	cl     *climber
	// fetch gets what the climb needs and the unit does not carry.
	fetch Skill
}

// NewRemoveScaffold is a cleanup asked for by name. It lets a record that was
// given up be tried again, or with forget drops it and leaves the world alone.
func NewRemoveScaffold(world path.Blocks, self func() belief.Snapshot, journal *scaffold.Journal, forget bool, opts ...Option) *Teardown {
	t := NewTeardown(world, self, journal, opts...)
	t.every = true
	t.begin = journal.Retry
	if forget {
		t.begin = journal.Forget
	}
	return t
}

func (t *Teardown) Name() string { return "remove_scaffold" }

func (t *Teardown) Ready(belief.Snapshot) error { return nil }

// Progress is the blocks taken down.
func (t *Teardown) Progress() int { return t.removed }

// Stop aborts a break in progress and shuts a supply chest left open.
func (t *Teardown) Stop(a Actuator) {
	if t.again != nil && t.again.fetch != nil {
		if s, ok := t.again.fetch.(Stopper); ok {
			s.Stop(a)
		}
		t.again.fetch = nil
	}
	if t.cb.open {
		t.cb.open = false
		p := a.Pose()
		_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: t.cb.pos, Phase: act.BreakAbort}})
	}
}

// Resume looks at the world again rather than carrying on a break or a walk.
func (t *Teardown) Resume() {
	t.still = 0
	t.busy, t.cb, t.nav, t.trip, t.again, t.homeward = false, cellBreak{}, nil, nil, nil, nil
}

func (t *Teardown) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		t.Stop(a)
		return Failed, err
	}
	if t.begin != nil {
		if err := t.begin(); err != nil {
			return Failed, err
		}
		t.begin = nil
	}
	pose := a.Pose()
	idle := act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}
	if err := t.stalled(pose); err != nil {
		t.Stop(a)
		// With nothing left to take down only the walk back is stuck, and the
		// cleanup is done.
		if !t.busy && len(t.standing()) == 0 {
			return Done, nil
		}
		return Failed, err
	}
	if t.from == nil {
		from := cellOf(pose.Feet)
		t.from = &from
	}
	// A climb is left to finish, being off the ground half the time, and so is
	// a trip to the chest, which may lead well away from the block.
	if t.again != nil && (t.again.cl != nil || t.again.fetch != nil) {
		return t.climbAgain(a)
	}
	// Breaking the block underfoot leaves the unit falling; reach is judged
	// from where it lands. A walk goes on, since a jump up needs its push for
	// the whole of the rise.
	if !pose.OnGround && !t.cb.open && t.nav == nil && t.trip == nil && t.homeward == nil {
		return Running, a.Tick(idle)
	}
	if !t.busy {
		standing := t.standing()
		found := false
		for _, b := range standing {
			if !t.left[b] {
				t.cur, found = b, true
				break
			}
		}
		if !found {
			if t.walkBack(a) {
				return Running, nil
			}
			if len(standing) == 0 {
				return Done, nil
			}
			return Failed, fmt.Errorf("%d scaffold blocks could not be removed", len(standing))
		}
		t.busy, t.cb, t.nav, t.trip, t.again, t.waited, t.stuck = true, cellBreak{}, nil, nil, nil, 0, 0
		t.leaves = map[protocol.BlockPos]bool{}
		t.away = t.away || t.cur.Away && !t.every
	}

	pos := protocol.BlockPos{t.cur.Pos[0], t.cur.Pos[1], t.cur.Pos[2]}
	name, known := t.world.Block(pos)
	if known && name != t.cur.Name && !grassed(t.cur.Name, name) {
		// An empty cell may be one whose block was sent and is not shown yet,
		// as after a death between the two, so it is watched before it is
		// forgotten.
		if !t.cb.started && path.Passable(name) && t.waited < confirmTicks {
			t.waited++
			return Running, a.Tick(idle)
		}
		if t.cb.started {
			t.removed++
		}
		open := t.cb.open
		// A walk that came within reach was left unfinished, and would let the
		// unit walk on before it has landed.
		t.busy, t.cb, t.nav = false, cellBreak{}, nil
		if err := t.journal.Remove(t.cur); err != nil {
			return Failed, err
		}
		if open {
			return Running, abortBreak(a, pose, pos)
		}
		return Running, a.Tick(idle)
	}

	if known && (t.cb.open || centre(pos).Sub(eyeOf(pose.Feet)).Len() <= scaffoldReach) {
		if t.cb.name == "" {
			t.holdPickaxe(a, t.cur.Name)
			t.cb = cellBreak{pos: pos, name: name}
		}
		done, err := driveBreak(t.world, &t.cb, a, pose)
		if err != nil {
			t.Stop(a)
			t.giveUp()
			return Running, a.Tick(idle)
		}
		if done {
			// The recorded block is there again, so it is broken afresh.
			t.cb = cellBreak{}
			return Running, a.Tick(idle)
		}
		return Running, nil
	}

	// A unit that died may be back at the world spawn, a long way off.
	if far := math.Hypot(float64(pos.X())+0.5-float64(pose.Feet.X()), float64(pos.Z())+0.5-float64(pose.Feet.Z())); far > tripBeyond {
		if t.trip == nil {
			trip := &GoHome{world: t.world, self: t.self, home: protocol.BlockPos{pos.X(), cellOf(pose.Feet).Y(), pos.Z()}, within: tripBeyond, noStandIn: true}
			t.nav, t.trip = nil, trip
		}
		switch st, _ := t.trip.Step(ctx, a); st {
		case Running:
			return Running, nil
		case Done:
			t.trip = nil
		default:
			t.trip = nil
			t.giveUp()
		}
		return Running, a.Tick(idle)
	}
	t.trip = nil

	if t.again != nil {
		return t.climbAgain(a)
	}
	if t.nav == nil {
		stand, ok := standUnder(t.world, pos, pose, t.canLeave(pose))
		if !ok {
			if t.again = t.helperFor(a, pos, pose); t.again != nil {
				return Running, a.Tick(idle)
			}
			return t.blocked(a, idle)
		}
		t.nav = newNavigator(t.world, stand, arriveSlack)
	}
	switch st, _ := t.nav.step(a); st {
	case Running:
		return Running, nil
	case Done:
		t.nav = nil
		// Arrived and still out of reach: walking again would change nothing.
		if centre(pos).Sub(eyeOf(a.Pose().Feet)).Len() > scaffoldReach {
			t.giveUp()
		}
		return Running, a.Tick(idle)
	}
	return t.blocked(a, idle)
}

// standing lists the recorded blocks this run is to take down.
func (t *Teardown) standing() []scaffold.Block {
	start := centre(*t.from)
	return slices.DeleteFunc(t.journal.All(t.self().Dimension), func(b scaffold.Block) bool {
		return t.ignore[b] || !t.every && !b.Near(start.X(), start.Z())
	})
}

// stalled fails a cleanup that is getting nowhere, whatever holds it: a walk
// that never ends, or a unit that never comes to rest, would otherwise idle
// until the task's time ran out with nothing to show why.
func (t *Teardown) stalled(p act.Pose) error {
	mark := [3]int{t.removed, len(t.left), len(t.journal.All(t.self().Dimension))}
	if mark != t.mark || p.Feet.Sub(t.anchor).Len() > stallMove {
		t.still, t.mark, t.anchor = 0, mark, p.Feet
		return nil
	}
	if t.still++; t.still < stallTicks {
		return nil
	}
	if t.log != nil {
		t.log.Info("scaffold_stalled", map[string]any{
			"on_ground": p.OnGround, "feet_y": p.Feet.Y(), "riding": t.self().Vehicle,
			"standing": mark[2], "removed": mark[0], "ticks": t.still,
		})
	}
	return fmt.Errorf("%w: nothing came down and the unit did not move for %d ticks, on_ground=%t", errCleanupStalled, t.still, p.OnGround)
}

// holdPickaxe readies a pickaxe for a climb's stone, which by hand takes as
// long as a break is waited on. Scaffold blocks and dirt come down without one.
func (t *Teardown) holdPickaxe(a Actuator, name string) {
	if name == "dirt" || slices.Contains(scaffoldBlocks, name) {
		return
	}
	if tool, _, ok := bestPickaxe(t.self(), 0); ok {
		// Refused, the break is still worth trying by hand.
		_ = a.SelectHotbar(tool.Slot, tool)
	}
}

// blocked waits before giving a block up: the ground between may still be on
// its way to a unit that has just joined or respawned.
func (t *Teardown) blocked(a Actuator, idle act.Input) (Status, error) {
	t.nav = nil
	// A cell judged while the ground round it was loading is judged again.
	if t.stuck%leavesTicks == 0 {
		clear(t.leaves)
	}
	if t.stuck++; t.stuck > waitTicks {
		// What a climb left down a hole only makes the hole shallower, and
		// held on to it would fill the record until nothing more could be
		// climbed or built.
		// A block the world has not shown may be the very one underfoot, still
		// loading, so only one seen standing is let go.
		name, known := t.world.Block(protocol.BlockPos{t.cur.Pos[0], t.cur.Pos[1], t.cur.Pos[2]})
		// A pillar left behind is let go whatever it is made of, as nothing is
		// waiting to use the block again.
		if known && (name == t.cur.Name || grassed(t.cur.Name, name)) && (t.cur.Away || !slices.Contains(scaffoldBlocks, t.cur.Name)) && t.cur.Pos[1] < cellOf(a.Pose().Feet).Y() {
			t.busy = false
			if err := t.journal.Remove(t.cur); err != nil {
				return Failed, err
			}
		} else {
			t.giveUp()
		}
	}
	return Running, a.Tick(idle)
}

// walkBack takes the unit back to where it started once a pillar left behind
// has taken it elsewhere, and says whether it is still on the way.
func (t *Teardown) walkBack(a Actuator) bool {
	if !t.away || cellOf(a.Pose().Feet) == *t.from {
		return false
	}
	if t.homeward == nil {
		t.homeward = newNavigator(t.world, *t.from, climbArrive)
	}
	if st, _ := t.homeward.step(a); st == Running {
		return true
	}
	t.away, t.homeward = false, nil
	return false
}

func (t *Teardown) giveUp() {
	t.left[t.cur] = true
	t.busy, t.cb, t.nav, t.trip, t.again = false, cellBreak{}, nil, nil, nil
}

// helperFor picks a pillar beside a block too high to reach, within what the
// unit can get of that block: nil if there is none.
func (t *Teardown) helperFor(a Actuator, pos protocol.BlockPos, pose act.Pose) *reclimb {
	s := t.self()
	limit := count(s, t.cur.Name)
	if _, ok := t.supply(); s.Creative || ok {
		limit = pillarMax
	}
	var out *reclimb
	leaves := t.canLeave(pose)
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if dx == 0 && dz == 0 {
				continue
			}
			// From just high enough to be a pillar of one: ground a little further
			// down is still too far to break from.
			for y := pos.Y() - 3; y >= pos.Y()-pillarMax-2; y-- {
				base := protocol.BlockPos{pos.X() + dx, y, pos.Z() + dz}
				if !path.Standable(t.world, base) {
					continue
				}
				// Two below the block puts the eye about level with it.
				h := int(pos.Y()-y) - 2
				if h > limit || !clearAbove(t.world, base, h+1) || !leaves(base) {
					break
				}
				if _, err := path.FindFromPos(t.world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), base, 0); err != nil {
					if out == nil && errors.Is(err, path.ErrOnlyOut) {
						out = &reclimb{base: base, height: h}
					}
					break
				}
				return &reclimb{base: base, height: h}
			}
		}
	}
	return out
}

func clearAbove(world path.Blocks, base protocol.BlockPos, h int) bool {
	for dy := int32(0); dy <= int32(h); dy++ {
		if name, known := world.Block(protocol.BlockPos{base.X(), base.Y() + dy, base.Z()}); !known || name != "air" {
			return false
		}
	}
	return true
}

// supply is the chest more blocks may be taken from.
func (t *Teardown) supply() (protocol.BlockPos, bool) {
	if _, ok := t.world.(ChestWorld); !ok {
		return protocol.BlockPos{}, false
	}
	pos, ok := t.journal.Supply(t.self().Dimension)
	return pos, ok
}

// fetchFor takes the blocks a helper pillar is short of from the supply chest.
func (t *Teardown) fetchFor(a Actuator, idle act.Input) (Status, error) {
	r, name := t.again, t.cur.Name
	if r.fetch == nil {
		chest, ok := t.supply()
		if !ok {
			t.giveUp()
			return Running, a.Tick(idle)
		}
		r.fetch = NewWithdrawChest(t.world.(ChestWorld), t.self, chest,
			map[string]int{name: r.height - count(t.self(), name)}, Anywhere(name))
	}
	st, _ := r.fetch.Step(context.Background(), a)
	if st == Running {
		return Running, nil
	}
	r.fetch = nil
	if count(t.self(), name) < r.height {
		t.giveUp()
	}
	return Running, a.Tick(idle)
}

// climbAgain walks to the helper pillar and builds it, recording each block so
// that it comes down with the rest.
func (t *Teardown) climbAgain(a Actuator) (Status, error) {
	r, pose := t.again, a.Pose()
	idle := act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}
	if r.cl == nil {
		if s := t.self(); !s.Creative && (r.fetch != nil || count(s, t.cur.Name) < r.height) {
			return t.fetchFor(a, idle)
		}
		if cellOf(pose.Feet) != r.base {
			if t.nav == nil {
				t.nav = newNavigator(t.world, r.base, pillarArrive)
			}
			switch st, _ := t.nav.step(a); st {
			case Running:
				return Running, nil
			case Done:
				t.nav = nil
				if cellOf(a.Pose().Feet) != r.base {
					t.giveUp()
				}
				return Running, a.Tick(idle)
			}
			return t.blocked(a, idle)
		}
		t.nav = nil
		if h, ok := a.(holder); ok && !t.self().Creative {
			if err := h.Hold(t.cur.Name, r.height); errors.Is(err, act.ErrItemMoving) {
				return Running, a.Tick(idle)
			} else if err != nil {
				t.giveUp()
				return Running, a.Tick(idle)
			}
		}
		dim, add := t.self().Dimension, t.journal.Add
		if t.cur.Away {
			add = t.journal.AddAway
		}
		r.cl = &climber{world: t.world, self: t.self, block: t.cur.Name, height: r.height,
			record: func(c protocol.BlockPos, name string) error { return add(dim, c, name) }}
	}
	done, err := r.cl.step(a)
	switch {
	case err != nil:
		t.giveUp()
		return Running, a.Tick(idle)
	case done:
		// The blocks just recorded may sit above the one that was being got.
		t.busy, t.again = false, nil
		return Running, a.Tick(idle)
	}
	return Running, nil
}

// canLeave says whether the unit could get out of a cell again once everything
// recorded is down, either back where it is or well away. A drop into somewhere
// shut in would strand it where the pillar it is there to remove got it out
// from. A unit already standing on the record is on its way down, and is not
// held to that.
func (t *Teardown) canLeave(pose act.Pose) func(protocol.BlockPos) bool {
	from := cellOf(pose.Feet)
	gone := without{Blocks: t.world, cells: map[protocol.BlockPos]bool{}}
	for _, b := range t.journal.All(t.self().Dimension) {
		gone.cells[protocol.BlockPos{b.Pos[0], b.Pos[1], b.Pos[2]}] = true
	}
	for dy := int32(0); dy <= 1; dy++ {
		if gone.cells[protocol.BlockPos{from.X(), from.Y() - dy, from.Z()}] {
			return func(protocol.BlockPos) bool { return true }
		}
	}
	return func(c protocol.BlockPos) bool {
		// Only a way down can be a way in with none out.
		if c.Y() >= from.Y() {
			return true
		}
		if out, seen := t.leaves[c]; seen {
			return out
		}
		mid := centre(c)
		cells, far := path.Roam(gone, mid.X(), float32(c.Y()), mid.Z(), roamFar)
		out := far || slices.Contains(cells, from)
		if t.leaves == nil {
			t.leaves = map[protocol.BlockPos]bool{}
		}
		t.leaves[c] = out
		if !out {
			// Nowhere to be had from a shut-in cell is any better.
			for _, in := range cells {
				t.leaves[in] = false
			}
		}
		return out
	}
}

// without is the world as it would be with some cells cleared.
type without struct {
	path.Blocks
	cells map[protocol.BlockPos]bool
}

func (w without) Block(p protocol.BlockPos) (string, bool) {
	if w.cells[p] {
		return "air", true
	}
	return w.Blocks.Block(p)
}

func (w without) State(p protocol.BlockPos) (string, map[string]any, bool) {
	if s, ok := w.Blocks.(path.States); ok && !w.cells[p] {
		return s.State(p)
	}
	name, known := w.Block(p)
	return name, nil, known
}

// standPaths bounds the path searches spent looking for a spot that can be
// walked to.
const standPaths = 8

// standUnder is the nearest standable cell the unit can walk to and leave
// again, beside a block, below it or a little above, from which the block is
// within reach.
func standUnder(world path.Blocks, t protocol.BlockPos, pose act.Pose, leaves func(protocol.BlockPos) bool) (protocol.BlockPos, bool) {
	var found []protocol.BlockPos
	for dx := int32(-standAside); dx <= standAside; dx++ {
		for dz := int32(-standAside); dz <= standAside; dz++ {
			// The block's own column is left out: standing there is standing
			// under what is about to be broken, or in it.
			if dx == 0 && dz == 0 {
				continue
			}
			for dy := int32(-standBelow); dy <= standAbove; dy++ {
				c := protocol.BlockPos{t.X() + dx, t.Y() + dy, t.Z() + dz}
				if centre(t).Sub(standEye(c)).Len() > scaffoldReach-arriveSlack || !path.Standable(world, c) {
					continue
				}
				found = append(found, c)
			}
		}
	}
	slices.SortFunc(found, func(p, q protocol.BlockPos) int {
		return cmp.Compare(centre(p).Sub(pose.Feet).LenSqr(), centre(q).Sub(pose.Feet).LenSqr())
	})
	// The nearest spot may be the far side of a wall from the unit.
	var kept []protocol.BlockPos
	for _, c := range found {
		if len(kept) == standPaths {
			break
		}
		if leaves(c) {
			kept = append(kept, c)
		}
	}
	return firstWalkable(world, pose, kept)
}

// firstWalkable is the first of cells the unit can walk to. A unit caught in a
// hazard with a way to none gets the first all the same: the walk to it is what
// takes the unit out, and fails from there.
func firstWalkable(world path.Blocks, pose act.Pose, cells []protocol.BlockPos) (protocol.BlockPos, bool) {
	var out *protocol.BlockPos
	for _, c := range cells {
		_, err := path.FindFromPos(world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c, 0)
		if err == nil {
			return c, true
		}
		if out == nil && errors.Is(err, path.ErrOnlyOut) {
			out = &c
		}
	}
	if out != nil {
		return *out, true
	}
	return protocol.BlockPos{}, false
}
