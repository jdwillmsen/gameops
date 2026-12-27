package skill

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

const (
	// placeReach is how far the eye may be from the target's centre, the
	// server's own placement reach.
	placeReach = 4.5
	// confirmTicks is the window the server has to show the placed block:
	// about two seconds at its tick rate, generous for a loaded lab server.
	confirmTicks = 40
	// placeAsides bounds the steps out of the target's way, for a unit that
	// keeps being pushed back into it.
	placeAsides = 3
)

var errInBody = errors.New("the unit is standing in the target cell")

// errUnconfirmed is a placement the server never answered, which is how it
// refuses one into a cell something is standing in.
var errUnconfirmed = errors.New("the server did not confirm the placed block")

type placePhase int

const (
	plWalk placePhase = iota
	plPlace
	plConfirm
)

// Place puts one block of an item into a target cell. The build materials
// name their blocks as the items do, so the world confirming the item's own
// name at the target is the placement confirmed.
type Place struct {
	world  path.Blocks
	self   func() belief.Snapshot
	target protocol.BlockPos
	item   string
	// makes is the block the item becomes, where its name differs from the
	// item's.
	makes string
	log   Logger

	phase placePhase
	ap    approach
	// aside is the cell the unit is stepping to, out of the target's way.
	aside    *protocol.BlockPos
	asideNav *navigator
	asides   int
	steered  int
	waited   int
	retried  bool
	// late says an earlier click may still be shown, at any point.
	late bool
	// grows takes grass for the dirt it has grown on. Arena repair does not: its
	// plan is put back as it was.
	grows  bool
	placed bool
}

// NewPlaceBlock places one of item at the target cell.
func NewPlaceBlock(world path.Blocks, self func() belief.Snapshot, target protocol.BlockPos, item string, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Place{world: world, self: self, target: target, item: item, log: o.log, ap: approach{world: world, target: target}}
}

// newPlaceAs places item and waits for the world to show block.
func newPlaceAs(world path.Blocks, self func() belief.Snapshot, target protocol.BlockPos, item, block string, opts ...Option) Skill {
	p := NewPlaceBlock(world, self, target, item, opts...).(*Place)
	p.makes = block
	return p
}

func (p *Place) Name() string { return "place_block" }

func (p *Place) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	// A creative unit takes what it places; the actuator fails the step when
	// the creative inventory has no such item.
	if !s.Creative && count(s, p.item) < 1 {
		return fmt.Errorf("no %s in inventory", p.item)
	}
	return nil
}

func (p *Place) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	if err := overworld(p.self()); err != nil {
		return Failed, err
	}
	for {
		var o outcome
		// The server can show the first click's block late, while the retry is
		// still getting into place. A second click would find the cell taken.
		if (p.retried || p.late) && p.phase != plConfirm && p.stands() {
			return p.done().st, nil
		}
		switch p.phase {
		case plWalk:
			o = p.walk(a)
		case plPlace:
			o = p.place(a)
		case plConfirm:
			o = p.confirm(a)
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

// Progress is 1 once the block is confirmed, which the runner cannot count
// from the inventory: a placement spends the item rather than gathers it.
func (p *Place) Progress() int {
	if p.placed {
		return 1
	}
	return 0
}

func (p *Place) failed(err error) outcome {
	return outcome{st: Failed, err: err}
}

// cellError marks a failure of this one placement: the spot cannot be reached,
// is taken or was refused. A caller placing many blocks may go on to the next.
// Anything else (a dead connection, a cancelled run) is not marked and ends
// the work.
type cellError struct{ err error }

func (e cellError) Error() string { return e.err.Error() }
func (e cellError) Unwrap() error { return e.err }

func (p *Place) cellFailed(err error) outcome {
	var te tickError
	if errors.As(err, &te) {
		return p.failed(err)
	}
	return p.failed(cellError{err})
}

// walk brings the eye within reach of the target, with the body clear of it.
func (p *Place) walk(a Actuator) outcome {
	if p.aside != nil {
		return p.stepAside(a)
	}
	arrived, st, err := p.ap.step(a)
	switch {
	case arrived && p.standsInTarget(a.Pose().Feet):
		return p.startAside(a)
	case arrived:
		p.phase = plPlace
		return next
	case st == Failed:
		return p.cellFailed(err)
	}
	return outcome{st: Running}
}

// startAside heads for a cell beside the target that the block can be placed
// from. A unit held on its pillar has none.
func (p *Place) startAside(a Actuator) outcome {
	if p.ap.stay || p.asides >= placeAsides {
		return p.cellFailed(errInBody)
	}
	cell, ok := standNear(p.world, p.target, a.Pose(), 1)
	if !ok {
		return p.cellFailed(fmt.Errorf("%w, with nowhere in reach to step to", errInBody))
	}
	p.asides++
	p.aside, p.asideNav, p.steered = &cell, nil, 0
	return next
}

// stepAside takes the unit to the middle of the cell it chose. That is often
// the cell it is already in, off centre, where there is no path to walk.
func (p *Place) stepAside(a Actuator) outcome {
	pose := a.Pose()
	if cellOf(pose.Feet) != *p.aside {
		if p.asideNav == nil {
			p.asideNav = newNavigator(p.world, *p.aside, asideSlack)
		}
		st, err := p.asideNav.step(a)
		switch st {
		case Running:
			return outcome{st: Running}
		case Done:
			p.aside = nil
			return next
		}
		return p.cellFailed(fmt.Errorf("%w: stepping out of it: %w", errInBody, err))
	}
	mid := centre(*p.aside)
	if math.Hypot(float64(mid.X()-pose.Feet.X()), float64(mid.Z()-pose.Feet.Z())) <= asideSlack {
		p.aside = nil
		return next
	}
	if p.steered++; p.steered > shelterCentreTicks {
		return p.cellFailed(fmt.Errorf("%w: could not step out of it", errInBody))
	}
	yaw, _ := lookAt(eyeOf(pose.Feet), mgl32.Vec3{mid.X(), eyeOf(pose.Feet).Y(), mid.Z()})
	// Sneaking, so a step taken on a ledge does not walk off it.
	if err := a.Tick(act.Input{Forward: 1, Sneak: true, Yaw: yaw, Pitch: pose.Pitch}); err != nil {
		return p.failed(tickError{err})
	}
	return outcome{st: Running}
}

// blocksBody says the server refuses to put item where the unit stands, which
// it does without a word. An item that leaves a block with no collision goes
// anywhere.
func blocksBody(item string) bool {
	return !shape.Empty(item) && !strings.HasSuffix(item, "_seeds") && item != "potato" && item != "carrot"
}

func (p *Place) standsInTarget(feet mgl32.Vec3) bool {
	return blocksBody(p.item) && inBody(feet[0], feet[1], feet[2], p.target)
}

func (p *Place) place(a Actuator) outcome {
	// The server would take the click and drop the block, which the unit's
	// chunks never show, so it would read as placed.
	if repair.Falls(p.item) && wouldDrop(p.world, p.target) {
		return p.cellFailed(fmt.Errorf("%w: %s would fall", act.ErrNoSupport, p.item))
	}
	err := a.PlaceBlock(p.target, p.item)
	switch {
	case err == nil:
		p.phase, p.waited = plConfirm, 0
		return next
	case errors.Is(err, act.ErrItemMoving):
		// The stack is still travelling to the hotbar; keep the unit
		// ticking and try again until the wait says the answer is not
		// coming.
		if p.waited++; p.waited >= answerTicks {
			return p.cellFailed(fmt.Errorf("no answer to the move within %d ticks", answerTicks))
		}
		return p.idle(a)
	}
	if errors.Is(err, act.ErrOccupied) || errors.Is(err, act.ErrOutOfReach) || errors.Is(err, act.ErrNoSupport) || errors.Is(err, act.ErrNoItem) {
		return p.cellFailed(err)
	}
	return p.failed(err)
}

// confirm waits for the world to show the block, and on silence retries the
// placement once before failing.
func (p *Place) confirm(a Actuator) outcome {
	if p.stands() {
		return p.done()
	}
	if p.waited++; p.waited >= confirmTicks {
		if p.retried {
			return p.cellFailed(errUnconfirmed)
		}
		// Back to the walk, so a unit pushed into the target since is seen.
		p.retried, p.phase, p.waited = true, plWalk, 0
		return next
	}
	return p.idle(a)
}

// stands says the world shows the wanted block at the target.
func (p *Place) stands() bool {
	name, known := p.world.Block(p.target)
	return known && (name == p.makes || p.grows && grassed(p.makes, name) || placedAs(p.item, name))
}

func (p *Place) done() outcome {
	p.placed = true
	if p.log != nil {
		// The item only: the target is a lab coordinate.
		p.log.Info("block_placed", map[string]any{"item": p.item})
	}
	return outcome{st: Done}
}

// placedAs says whether a block name is what placing an item makes. They are
// the same for every item but a sapling, which a server that predates the
// per-species block names still reports as plain "sapling".
func placedAs(item, block string) bool {
	return block == item || (strings.HasSuffix(item, "_sapling") && block == "sapling")
}

func (p *Place) idle(a Actuator) outcome {
	pose := a.Pose()
	if err := a.Tick(act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}); err != nil {
		return p.failed(tickError{err})
	}
	return outcome{st: Running}
}
