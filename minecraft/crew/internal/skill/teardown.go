package skill

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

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
	standAside = 4
	// tripBeyond is how near, over the ground, a hop-wise walk brings the unit
	// before an ordinary path takes over.
	tripBeyond = 8
)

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
	// left holds the blocks this run could not get to.
	left map[scaffold.Block]bool
}

// NewTeardown removes what the journal records in the unit's dimension.
func NewTeardown(world path.Blocks, self func() belief.Snapshot, journal *scaffold.Journal) *Teardown {
	return &Teardown{world: world, self: self, journal: journal, left: map[scaffold.Block]bool{}}
}

// NewRemoveScaffold is a cleanup asked for by name. It lets a record that was
// given up be tried again, or with forget drops it and leaves the world alone.
func NewRemoveScaffold(world path.Blocks, self func() belief.Snapshot, journal *scaffold.Journal, forget bool) *Teardown {
	t := NewTeardown(world, self, journal)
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

// Stop aborts a break in progress.
func (t *Teardown) Stop(a Actuator) {
	if t.cb.open {
		t.cb.open = false
		p := a.Pose()
		_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: t.cb.pos, Phase: act.BreakAbort}})
	}
}

// Resume looks at the world again rather than carrying on a break or a walk.
func (t *Teardown) Resume() { t.busy, t.cb, t.nav, t.trip = false, cellBreak{}, nil, nil }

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
	// Breaking the block underfoot leaves the unit falling; reach is judged
	// from where it lands.
	if !pose.OnGround && !t.cb.open {
		return Running, a.Tick(idle)
	}
	if !t.busy {
		standing := slices.DeleteFunc(t.journal.Standing(t.self().Dimension), func(b scaffold.Block) bool { return t.ignore[b] })
		found := false
		for _, b := range standing {
			if !t.left[b] {
				t.cur, found = b, true
				break
			}
		}
		if !found {
			if len(standing) == 0 {
				return Done, nil
			}
			return Failed, fmt.Errorf("%d scaffold blocks could not be removed", len(standing))
		}
		t.busy, t.cb, t.nav, t.trip, t.waited, t.stuck = true, cellBreak{}, nil, nil, 0, 0
	}

	pos := protocol.BlockPos{t.cur.Pos[0], t.cur.Pos[1], t.cur.Pos[2]}
	name, known := t.world.Block(pos)
	if known && name != t.cur.Name {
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
		t.busy, t.cb = false, cellBreak{}
		if err := t.journal.Remove(t.cur); err != nil {
			return Failed, err
		}
		return Running, a.Tick(idle)
	}

	if known && (t.cb.open || centre(pos).Sub(eyeOf(pose.Feet)).Len() <= scaffoldReach) {
		if t.cb.name == "" {
			t.cb = cellBreak{pos: pos, name: name}
		}
		if _, err := driveBreak(t.world, &t.cb, a, pose); err != nil {
			t.Stop(a)
			t.giveUp()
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

	if t.nav == nil {
		stand, ok := standUnder(t.world, pos, pose)
		if !ok {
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

// blocked waits before giving a block up: the ground between may still be on
// its way to a unit that has just joined or respawned.
func (t *Teardown) blocked(a Actuator, idle act.Input) (Status, error) {
	t.nav = nil
	if t.stuck++; t.stuck > waitTicks {
		t.giveUp()
	}
	return Running, a.Tick(idle)
}

func (t *Teardown) giveUp() {
	t.left[t.cur] = true
	t.busy, t.cb, t.nav, t.trip = false, cellBreak{}, nil, nil
}

// standPaths bounds the path searches spent looking for a spot that can be
// walked to.
const standPaths = 8

// standUnder is the nearest standable cell the unit can walk to, beside a
// block or below it, from which the block is within reach.
func standUnder(world path.Blocks, t protocol.BlockPos, pose act.Pose) (protocol.BlockPos, bool) {
	var found []protocol.BlockPos
	for dx := int32(-standAside); dx <= standAside; dx++ {
		for dz := int32(-standAside); dz <= standAside; dz++ {
			// The block's own column is left out: standing there is standing
			// under what is about to be broken, or in it.
			if dx == 0 && dz == 0 {
				continue
			}
			for dy := int32(-standBelow); dy <= 0; dy++ {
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
	for _, c := range found[:min(len(found), standPaths)] {
		if _, err := path.FindFromPos(world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c, 0); err == nil {
			return c, true
		}
	}
	return protocol.BlockPos{}, false
}
