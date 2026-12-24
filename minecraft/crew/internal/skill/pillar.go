package skill

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

const (
	// pillarMax is the tallest pillar whose top can still be broken from the
	// ground by a unit that died or was knocked off it.
	pillarMax = 5
	// scaffoldLoad is what one trip to the chest takes: broken by hand a
	// scaffold block drops nothing, so every pillar uses its blocks up.
	scaffoldLoad = 32
	// pillarSpan is how far outside the stamp's footprint a pillar may stand.
	pillarSpan = 4
	// pillarPaths bounds the path searches one choice of pillar may spend.
	pillarPaths = 12
	// pillarArrive is close enough to a base cell to be inside it.
	pillarArrive = 0.4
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
	return hi-lo >= pillarMax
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

// planPerch chooses the pillar that brings the current cell and the most
// others within reach, and sets the queue up for it.
func (b *Build) planPerch(a Actuator, why error) bool {
	if b.journal == nil {
		return false
	}
	block, ok := b.scaffoldBlock(a)
	if !ok {
		return false
	}
	pending := append(append([]int{b.cur}, b.queue...), b.deferred...)
	slices.Sort(pending)
	base, height, cells, ok := b.choosePillar(a, pending)
	if !ok {
		return false
	}
	p := &perch{base: base, height: height, block: block, cells: cells, before: b.Progress(), why: why}
	for _, i := range pending {
		if !slices.Contains(cells, i) {
			p.held = append(p.held, i)
		}
	}
	b.perch, b.queue, b.deferred = p, nil, nil
	b.nav, b.place, b.fetch = nil, nil, nil
	b.stage = bsScaffoldWalk
	if b.survival() {
		b.stage = bsScaffoldSupply
	}
	return true
}

type pillarChoice struct {
	base   protocol.BlockPos
	height int
	cells  []int
	dist   float32
}

func (b *Build) choosePillar(a Actuator, pending []int) (protocol.BlockPos, int, []int, bool) {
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
	var found []pillarChoice
	for x := lo.X() - pillarSpan; x <= hi.X()+pillarSpan; x++ {
		for z := lo.Z() - pillarSpan; z <= hi.Z()+pillarSpan; z++ {
			if dx, dz := x-target.X(), z-target.Z(); dx*dx+dz*dz > placeSpan*placeSpan {
				continue
			}
			for y := lo.Y() - 1; y <= hi.Y(); y++ {
				base := protocol.BlockPos{x, y, z}
				if !path.Standable(b.world, base) {
					continue
				}
				for h := 1; h <= pillarMax && b.pillarClear(base, h, wanted); h++ {
					eye := standEye(protocol.BlockPos{x, y + int32(h), z})
					if centre(target).Sub(eye).Len() > placeReach-arriveSlack {
						continue
					}
					c := pillarChoice{base: base, height: h, dist: centre(base).Sub(pose.Feet).LenSqr()}
					for _, i := range pending {
						if centre(b.spec.Cells[i].Pos).Sub(eye).Len() <= placeReach-arriveSlack {
							c.cells = append(c.cells, i)
						}
					}
					found = append(found, c)
				}
			}
		}
	}
	slices.SortStableFunc(found, func(p, q pillarChoice) int {
		if n := len(q.cells) - len(p.cells); n != 0 {
			return n
		}
		if n := p.height - q.height; n != 0 {
			return n
		}
		return cmp.Compare(p.dist, q.dist)
	})
	searched := map[protocol.BlockPos]bool{}
	for _, c := range found {
		if searched[c.base] {
			continue
		}
		if len(searched) == pillarPaths {
			break
		}
		searched[c.base] = true
		if _, err := path.FindFromPos(b.world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c.base, 0); err != nil {
			continue
		}
		return c.base, c.height, c.cells, true
	}
	return protocol.BlockPos{}, 0, nil, false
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
		return outcome{st: Running}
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
}

// takeDown removes the pillar, or whatever scaffolding was found standing.
func (b *Build) takeDown(a Actuator) outcome {
	if b.teardown == nil {
		b.teardown = NewTeardown(b.world, b.self, b.journal)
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
	if p := b.perch; p != nil {
		if b.Progress() == p.before {
			return outcome{st: Failed, err: fmt.Errorf("placing a block from scaffolding did not help: %w", p.why)}
		}
		b.abandonPerch()
	}
	b.stage = bsPick
	return next
}
