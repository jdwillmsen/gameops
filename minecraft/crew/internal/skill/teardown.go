package skill

import (
	"context"
	"fmt"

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
	waited  int
	// left holds the blocks this run could not get to.
	left map[scaffold.Block]bool
}

// NewTeardown removes what the journal records in the unit's dimension.
func NewTeardown(world path.Blocks, self func() belief.Snapshot, journal *scaffold.Journal) *Teardown {
	return &Teardown{world: world, self: self, journal: journal, left: map[scaffold.Block]bool{}}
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
func (t *Teardown) Resume() { t.busy, t.cb, t.nav = false, cellBreak{}, nil }

func (t *Teardown) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		t.Stop(a)
		return Failed, err
	}
	pose := a.Pose()
	idle := act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}
	// Breaking the block underfoot leaves the unit falling; reach is judged
	// from where it lands.
	if !pose.OnGround && !t.cb.open {
		return Running, a.Tick(idle)
	}
	if !t.busy {
		standing := t.journal.Standing(t.self().Dimension)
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
			if err := t.journal.Failed(); err != nil {
				return Failed, err
			}
			return Failed, fmt.Errorf("%d scaffold blocks could not be removed", len(standing))
		}
		t.busy, t.cb, t.nav, t.waited = true, cellBreak{}, nil, 0
	}

	pos := protocol.BlockPos{t.cur.Pos[0], t.cur.Pos[1], t.cur.Pos[2]}
	name, known := t.world.Block(pos)
	if known && name != t.cur.Name {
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

	if t.nav == nil {
		stand, ok := standUnder(t.world, pos, pose)
		if !ok {
			// The chunk may still be on its way to a unit that just joined.
			if t.waited++; known || t.waited > waitTicks {
				t.giveUp()
			}
			return Running, a.Tick(idle)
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
	t.giveUp()
	return Running, a.Tick(idle)
}

func (t *Teardown) giveUp() {
	t.left[t.cur] = true
	t.busy, t.cb, t.nav = false, cellBreak{}, nil
}

// standUnder is the nearest standable cell, beside a block or below it, from
// which it is within reach.
func standUnder(world path.Blocks, t protocol.BlockPos, pose act.Pose) (protocol.BlockPos, bool) {
	best, bestD, found := protocol.BlockPos{}, float32(1e30), false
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
				if d := centre(c).Sub(pose.Feet).LenSqr(); d < bestD {
					best, bestD, found = c, d, true
				}
			}
		}
	}
	return best, found
}
