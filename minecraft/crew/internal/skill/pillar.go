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
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

const (
	// pillarMax reaches the top of the tallest blueprint in the library. A unit
	// on it takes it down underfoot; one that fell off has to climb again.
	pillarMax = 16
	// groundReach is how high a stamp may rise above its lowest cell and still
	// be built without scaffolding.
	groundReach = 4
	// perchReach is what a pillar is planned with: it allows for how far off
	// the middle a unit may stand. A pillar leaves no room to step closer, so
	// it cannot afford the slack a walking arrival needs.
	perchReach = placeReach - pillarArrive
	// scaffoldLoad is what one trip to the chest takes: broken by hand a
	// scaffold block drops nothing, so every pillar uses its blocks up.
	scaffoldLoad = 32
	// pillarSpan is how far outside the stamp's footprint a pillar may stand.
	pillarSpan = 4
	// pillarPaths and levelPaths bound the path searches one choice of pillar
	// may spend, in all and on bases of one height: the structure's own ledges
	// reach the most cells and mostly cannot be walked to, and must not use up
	// the searches the ground needs.
	pillarPaths = 32
	levelPaths  = 6
	// ledgeSpan bounds how far a unit walks from its pillar's top.
	ledgeSpan = 6
	// pillarArrive is close enough to a base cell to be inside it.
	pillarArrive = 0.4
	// topArrive keeps the whole body over the pillar, or breaking the block
	// underfoot would leave the unit resting on the ledge beside it.
	topArrive = 0.15
)

// errReach marks a cell the unit could not get near enough to, the one failure
// standing higher can cure.
var errReach = errors.New("out of reach")

// scaffoldBlocks are the blocks a pillar may be built of, both broken quickly
// by hand and neither turning into anything else where it stands.
var scaffoldBlocks = []string{"netherrack", "sandstone"}

const (
	// holdTries and holdPause bound and space the asks for the scaffold block
	// to be brought to the hotbar.
	holdTries = 5
	holdPause = 10
)

// holder is implemented by an actuator that can ready an item for placing.
type holder interface {
	Hold(item string, n int) error
}

// perch is one temporary pillar and the cells it is for.
type perch struct {
	base   protocol.BlockPos
	height int
	block  string
	// cells are the ones within reach from the top; held are all the others
	// still to do, set aside until the unit is down again.
	cells, held []int
	up          bool
	// before is the progress when the pillar was chosen: one that adds nothing
	// would be chosen again for ever.
	before int
	why    error
	cl     *climber
	// stand is a spot on the built structure the cells are placed from, level
	// with the top, when no pillar alone reaches them.
	stand *protocol.BlockPos
	// refused and pause track getting the scaffold block to the hotbar.
	refused, pause int
}

func (p *perch) top() protocol.BlockPos {
	return protocol.BlockPos{p.base.X(), p.base.Y() + int32(p.height), p.base.Z()}
}

func (b *Build) perched() bool { return b.perch != nil && b.perch.up }

func (b *Build) scaffoldStanding() bool {
	return b.journal != nil && len(b.journal.Standing(b.self().Dimension)) > 0
}

func (b *Build) scaffoldBlock(a Actuator) (string, bool) {
	used := map[string]bool{}
	for _, c := range b.spec.Cells {
		used[c.Block] = true
	}
	items := a.ItemTable()
	for _, name := range scaffoldBlocks {
		if !used[name] && items[name] != 0 {
			return name, true
		}
	}
	return "", false
}

// mayClimb says the stamp is tall enough that some of it may be out of reach
// from the ground.
func (b *Build) mayClimb() bool {
	if b.journal == nil || len(b.spec.Cells) == 0 {
		return false
	}
	lo, hi := b.spec.Cells[0].Pos.Y(), b.spec.Cells[0].Pos.Y()
	for _, c := range b.spec.Cells {
		lo, hi = min(lo, c.Pos.Y()), max(hi, c.Pos.Y())
	}
	return hi-lo > groundReach
}

// adoptScaffolding drops the record of any block standing where the stamp asks
// for that same block: it is part of the build now, and taking it down as
// scaffolding would leave a hole in a stamp reported complete.
func (b *Build) adoptScaffolding() error {
	if !b.scaffoldStanding() {
		return nil
	}
	wanted := map[protocol.BlockPos]string{}
	for _, c := range b.spec.Cells {
		wanted[c.Pos] = c.Block
	}
	for _, s := range b.journal.Standing(b.self().Dimension) {
		if wanted[protocol.BlockPos{s.Pos[0], s.Pos[1], s.Pos[2]}] == s.Name {
			if err := b.journal.Remove(s); err != nil {
				return err
			}
		}
	}
	return nil
}

// leaveStanding accepts what is recorded now as stuck for this stamp.
func (b *Build) leaveStanding() {
	b.stuck = map[scaffold.Block]bool{}
	for _, s := range b.journal.Standing(b.self().Dimension) {
		b.stuck[s] = true
	}
}

// planPerch starts the search for the pillar that brings the current cell and
// the most others within reach. It reports false when there is none to try.
func (b *Build) planPerch(a Actuator, why error) bool {
	if b.journal == nil {
		return false
	}
	if _, ok := b.scaffoldBlock(a); !ok {
		return false
	}
	pending := append(append([]int{b.cur}, b.queue...), b.deferred...)
	slices.Sort(pending)
	direct, walked := b.pillarChoices(a, pending)
	if len(direct)+len(walked) == 0 {
		return false
	}
	b.search = newPillarSearch(direct, walked)
	b.search.why, b.search.pending = why, pending
	b.nav, b.place, b.stage = nil, nil, bsPillarPlan
	return true
}

// searchPillar carries the search on and sets the queue up for what it finds.
func (b *Build) searchPillar(a Actuator) outcome {
	s := b.search
	c, ok, over := s.step(b.world, a.Pose(), &b.dead)
	if !over {
		return b.stand(a)
	}
	b.search, b.stage = nil, bsPick
	block, held := b.scaffoldBlock(a)
	if !ok || !held {
		b.gave++
		return b.abandonCell(s.why)
	}
	// Without it a cleanup can only climb with what the unit still carries.
	if b.survival() {
		if err := b.journal.SetSupply(b.self().Dimension, *b.spec.Materials); err != nil && b.log != nil {
			b.log.Info("scaffold_supply_unrecorded", map[string]any{"reason": err.Error()})
		}
	}
	p := &perch{base: c.base, height: c.height, stand: c.stand, block: block, cells: c.cells, before: b.Progress(), why: s.why}
	for _, i := range s.pending {
		if !slices.Contains(c.cells, i) {
			p.held = append(p.held, i)
		}
	}
	b.perch, b.queue, b.deferred = p, nil, nil
	b.nav, b.place, b.fetch = nil, nil, nil
	b.dead.forget()
	b.stage = bsScaffoldWalk
	if b.survival() {
		b.stage = bsScaffoldSupply
	}
	return next
}

type pillarChoice struct {
	base   protocol.BlockPos
	height int
	cells  []int
	dist   float32
	stand  *protocol.BlockPos
}

// comparePillars ranks the pillar that reaches most first, then the shortest,
// then the nearest.
func comparePillars(p, q pillarChoice) int {
	if n := len(q.cells) - len(p.cells); n != 0 {
		return n
	}
	if n := p.height - q.height; n != 0 {
		return n
	}
	return cmp.Compare(p.dist, q.dist)
}

// pillarChoices are the pillars that would serve the current cell: direct from
// the top, or walked to from there.
func (b *Build) pillarChoices(a Actuator, pending []int) (direct, walked []pillarChoice) {
	lo, hi := b.spec.Cells[0].Pos, b.spec.Cells[0].Pos
	for _, c := range b.spec.Cells {
		for i := range 3 {
			lo[i], hi[i] = min(lo[i], c.Pos[i]), max(hi[i], c.Pos[i])
		}
	}
	wanted := make(map[protocol.BlockPos]bool, len(pending))
	for _, i := range pending {
		wanted[b.spec.Cells[i].Pos] = true
	}
	target := b.cell().Pos
	pose := a.Pose()
	within := func(eye mgl32.Vec3) []int {
		var cells []int
		for _, i := range pending {
			c := b.spec.Cells[i].Pos
			if centre(c).Sub(eye).Len() <= perchReach && c != cellOf(eye) {
				cells = append(cells, i)
			}
		}
		return cells
	}
	span := int32(pillarSpan)
	for x := lo.X() - span; x <= hi.X()+span; x++ {
		for z := lo.Z() - span; z <= hi.Z()+span; z++ {
			for y := lo.Y() - 1; y <= hi.Y(); y++ {
				base := protocol.BlockPos{x, y, z}
				if !path.Standable(b.world, base) {
					continue
				}
				for h := 1; h <= pillarMax && b.pillarClear(base, h, wanted); h++ {
					top := protocol.BlockPos{x, y + int32(h), z}
					eye := standEye(top)
					dist := centre(base).Sub(pose.Feet).LenSqr()
					if centre(target).Sub(eye).Len() <= perchReach {
						direct = append(direct, pillarChoice{base: base, height: h, dist: dist, cells: within(eye)})
						continue
					}
					if stand, ok := b.ledge(top, target); ok {
						walked = append(walked, pillarChoice{base: base, height: h, dist: dist, cells: within(standEye(stand)), stand: &stand})
					}
				}
			}
		}
	}
	return direct, walked
}

// ledge is a spot on the structure, walked to on the level from a pillar's
// top, from which target is within reach. A walk that dropped on the way could
// not be retraced to take the pillar down.
func (b *Build) ledge(top, target protocol.BlockPos) (protocol.BlockPos, bool) {
	for _, d := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		first := protocol.BlockPos{top.X() + d[0], top.Y(), top.Z() + d[1]}
		if !path.Standable(b.world, first) {
			continue
		}
		seen := map[protocol.BlockPos]bool{first: true, top: true}
		for queue := []protocol.BlockPos{first}; len(queue) > 0; queue = queue[1:] {
			c := queue[0]
			if centre(target).Sub(standEye(c)).Len() <= perchReach && (c.X() != target.X() || c.Z() != target.Z()) {
				return c, true
			}
			for _, e := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				n := protocol.BlockPos{c.X() + e[0], c.Y(), c.Z() + e[1]}
				if seen[n] || abs32(n.X()-top.X()) > ledgeSpan || abs32(n.Z()-top.Z()) > ledgeSpan || !path.Standable(b.world, n) {
					continue
				}
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return protocol.BlockPos{}, false
}

// scaffoldWalk names one walk on the structure by where it goes and what
// follows it.
type scaffoldWalk struct {
	to   protocol.BlockPos
	then buildStage
}

// scaffoldStep walks between the pillar's top and the spot the cells are
// placed from.
func (b *Build) scaffoldStep(a Actuator, to protocol.BlockPos, within float32, then buildStage) outcome {
	pose := a.Pose()
	feet := pose.Feet
	off := math.Hypot(float64(feet.X()-centre(to).X()), float64(feet.Z()-centre(to).Z()))
	if cellOf(feet) == to && pose.OnGround && off <= float64(within) {
		b.nav, b.stage, b.closing = nil, then, 0
		return next
	}
	// A unit already on the pillar top can sit just outside the tight arrival
	// with no speed left: the walk brakes inside 0.4 and waits for momentum
	// that is gone, then gives up. Closing the last of the gap keeps the body
	// over the block that is about to be broken underfoot. A block beside it,
	// or a server correction each tick, can hold it there, so the last-gap
	// step is given waitTicks and then the walk is left to the navigator. The
	// count lasts for the whole walk: one that restarted with each nudge would
	// never run out, and would keep the navigator from counting its own.
	if walk := (scaffoldWalk{to: to, then: then}); b.closingFor != walk {
		b.closingFor, b.closing = walk, 0
	}
	closeGap := len(b.pool()) > 0 && cellOf(feet) == to && pose.OnGround && float64(pose.Carry.Len()) <= settledSpeed
	if closeGap && b.closing < waitTicks {
		b.closing++
		b.nav = nil
		dx, dz := float64(centre(to).X()-feet.X()), float64(centre(to).Z()-feet.Z())
		yaw := pose.Yaw
		if off > 1e-3 {
			yaw = float32(math.Atan2(-dx, dz) * 180 / math.Pi)
		}
		if err := a.Tick(act.Input{Forward: 1, Yaw: yaw}); err != nil {
			return outcome{st: Failed, err: err}
		}
		return outcome{st: Running}
	}
	if b.nav == nil {
		b.nav = newNavigator(b.world, to, float64(within))
	}
	st, err := b.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		b.nav, b.stage, b.closing = nil, then, 0
		return outcome{st: Running}
	}
	b.closing = 0
	return outcome{st: Failed, err: fmt.Errorf("walking on the structure: %w", err)}
}

// pillarClear says a pillar of h blocks on base, with the unit on top, would
// take up only empty cells that the stamp is not still waiting to fill.
func (b *Build) pillarClear(base protocol.BlockPos, h int, wanted map[protocol.BlockPos]bool) bool {
	for dy := int32(0); dy <= int32(h)+1; dy++ {
		c := protocol.BlockPos{base.X(), base.Y() + dy, base.Z()}
		if name, known := b.world.Block(c); !known || name != "air" || wanted[c] {
			return false
		}
	}
	return true
}

// scaffoldSupply fetches, before the unit leaves the ground, the pillar's
// blocks and what the cells reached from it need.
func (b *Build) scaffoldSupply(a Actuator) outcome {
	p := b.perch
	need := map[string]int{p.block: p.height}
	for _, i := range p.cells {
		need[blueprint.Item(b.spec.Cells[i].Block)]++
	}
	if b.fetch == nil {
		s := b.self()
		want := map[string]int{}
		for name, n := range need {
			if n > count(s, name) {
				want[name] = n - count(s, name)
			}
		}
		if len(want) == 0 {
			b.stage = bsScaffoldWalk
			return next
		}
		world, ok := b.world.(ChestWorld)
		if !ok {
			return outcome{st: Failed, err: errors.New("the world cannot open a chest")}
		}
		b.fetch = NewWithdrawChest(world, b.self, *b.spec.Materials, want, WithLogger(b.log), Anywhere(p.block))
	}
	st, err := b.fetch.Step(context.Background(), a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Failed:
		return outcome{st: Failed, err: fmt.Errorf("fetching materials: %w", err)}
	}
	b.fetch = nil
	if count(b.self(), p.block) < p.height {
		return outcome{st: Failed, err: fmt.Errorf("the materials chest has not enough %s for scaffolding", p.block)}
	}
	b.stage = bsScaffoldWalk
	return next
}

// stand sends the tick's one input and stays where the unit is.
func (b *Build) stand(a Actuator) outcome {
	pose := a.Pose()
	if err := a.Tick(act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}); err != nil {
		return outcome{st: Failed, err: tickError{err}}
	}
	return outcome{st: Running}
}

// scaffoldWalk takes the unit into the cell the pillar starts in.
func (b *Build) scaffoldWalk(a Actuator) outcome {
	p := b.perch
	pose := a.Pose()
	if cellOf(pose.Feet) == p.base && pose.OnGround {
		// The climber builds in whatever cell it finds the unit in, so one still
		// sliding would raise the pillar in a column nothing checked.
		if pose.Carry.Len() > settledSpeed {
			return b.stand(a)
		}
		// The block goes to the hotbar now: mid-jump there is no time to move
		// it, and no screen to move it through.
		if h, ok := a.(holder); ok && b.survival() {
			if p.pause > 0 {
				p.pause--
				return b.stand(a)
			}
			switch err := h.Hold(p.block, p.height); {
			case errors.Is(err, act.ErrItemMoving):
				return b.stand(a)
			case err != nil:
				if p.refused++; p.refused >= holdTries {
					return outcome{st: Failed, err: fmt.Errorf("readying %s for scaffolding: %w", p.block, err)}
				}
				p.pause = holdPause
				return b.stand(a)
			}
		}
		b.nav, b.stage = nil, bsScaffoldClimb
		journal, dim := b.journal, b.self().Dimension
		p.cl = &climber{world: b.world, self: b.self, log: b.log, block: p.block, height: p.height,
			record: func(c protocol.BlockPos, name string) error { return journal.Add(dim, c, name) }}
		return next
	}
	if b.nav == nil {
		b.nav = newNavigator(b.world, p.base, pillarArrive)
	}
	st, err := b.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		b.nav = nil
		if cellOf(a.Pose().Feet) != p.base {
			return outcome{st: Failed, err: errors.New("could not get to where the pillar starts")}
		}
		// Arriving is judged by distance alone, and a unit still in the air
		// only lands if it goes on sending input.
		return b.stand(a)
	}
	return outcome{st: Failed, err: fmt.Errorf("getting to where the pillar starts: %w", err)}
}

func (b *Build) scaffoldClimb(a Actuator) outcome {
	p := b.perch
	done, err := p.cl.step(a)
	if err != nil {
		return outcome{st: Failed, err: fmt.Errorf("building scaffolding: %w", err)}
	}
	if !done {
		return outcome{st: Running}
	}
	p.up, p.cl = true, nil
	b.rep.Pillars++
	b.queue = slices.Clone(p.cells)
	b.stage = bsPick
	if p.stand != nil {
		b.stage = bsScaffoldLedge
	}
	return next
}

// watchPerch notices a unit that is no longer on its pillar.
func (b *Build) watchPerch(a Actuator) {
	if !b.perched() || b.stage == bsTeardown {
		return
	}
	pose := a.Pose()
	if pose.OnGround && pose.Feet.Y() < float32(b.perch.top().Y())-0.5 {
		b.Stop(a)
		if b.stage != bsPick {
			b.queue = append([]int{b.cur}, b.queue...)
		}
		b.abandonPerch()
		b.stage = bsTeardown
		b.nav, b.cb, b.place = nil, cellBreak{}, nil
	}
}

// abandonPerch puts every cell the pillar was holding back in the queue.
func (b *Build) abandonPerch() {
	b.closing = 0
	p := b.perch
	cells := append(append([]int{}, b.queue...), p.held...)
	switch {
	case !p.up:
		cells = append(cells, p.cells...)
	case b.stage != bsPick && b.stage != bsTeardown:
		cells = append(cells, b.cur)
	}
	slices.Sort(cells)
	b.queue, b.deferred, b.perch, b.stage = slices.Compact(cells), nil, nil, bsPick
	// Sorting put the doors and water back among the rest.
	b.holdLast()
}

// takeDown removes the pillar, or whatever scaffolding was found standing.
func (b *Build) takeDown(a Actuator) outcome {
	if b.teardown == nil {
		b.teardown = NewTeardown(b.world, b.self, b.journal, WithLogger(b.log))
		b.teardown.ignore = b.stuck
	}
	st, err := b.teardown.Step(context.Background(), a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Failed:
		// Its own pillar left standing ends the stamp. An older block that
		// cannot be had is reported and built around.
		if b.perch != nil {
			return outcome{st: Failed, err: err}
		}
		b.leaveStanding()
	}
	b.teardown = nil
	b.dead.forget()
	if p := b.perch; p != nil {
		if b.Progress() == p.before {
			return outcome{st: Failed, err: fmt.Errorf("placing a block from scaffolding did not help: %w", p.why)}
		}
		b.abandonPerch()
	}
	b.stage = bsPick
	return next
}
