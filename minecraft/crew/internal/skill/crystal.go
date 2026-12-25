package skill

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	crystalItem = "end_crystal"
	// crystalFace is the upper side of a block.
	crystalFace = 1
	// crystalClear is how far off the crystal's column the unit stands. A
	// crystal is two blocks wide, and the server refuses one that would
	// overlap any entity, the unit placing it included.
	crystalClear = 2
	// crystalAimTicks is how long the unit looks at the block before the
	// click: the server reads the look of the inputs before it.
	crystalAimTicks = 5
)

var (
	errNoCrystalPlaced = errors.New("the server did not take the crystal")
	// A crystal leaves fire on the bedrock under it, which stays when the
	// crystal is destroyed, and the server refuses the next one there.
	errCrystalBlocked = errors.New("the block to set the crystal on is not clear above")
)

// PlaceCrystal walks to a block of the End's exit portal and sets an end
// crystal on it, as a player does: four of them bring the dragon back, which
// no console command can.
type PlaceCrystal struct {
	self  func() belief.Snapshot
	block protocol.BlockPos

	world   path.Blocks
	nav     *navigator
	arrived bool
	aimed   int
	held    int
	clicked bool
	waited  int
	placed  bool
}

// NewPlaceCrystal sets a crystal on top of block.
func NewPlaceCrystal(world path.Blocks, self func() belief.Snapshot, block protocol.BlockPos) Skill {
	return &PlaceCrystal{self: self, block: block, world: world}
}

func (p *PlaceCrystal) Name() string { return "place_crystal" }

func end(s belief.Snapshot) error {
	if s.Dimension != packet.DimensionEnd {
		return errors.New("only the End is supported")
	}
	return nil
}

func (p *PlaceCrystal) Ready(s belief.Snapshot) error {
	if err := end(s); err != nil {
		return err
	}
	if count(s, crystalItem) < 1 {
		return fmt.Errorf("no %s in inventory", crystalItem)
	}
	return nil
}

func (p *PlaceCrystal) Progress() int {
	if p.placed {
		return 1
	}
	return 0
}

// Resume walks back after a fight; a crystal already clicked is only waited on.
func (p *PlaceCrystal) Resume() { p.arrived, p.nav, p.aimed = false, nil, 0 }

// aim is the look from a unit standing at feet to the top of the block.
func (p *PlaceCrystal) aim(feet mgl32.Vec3) (yaw, pitch float32) {
	d := mgl32.Vec3{float32(p.block.X()) + 0.5, float32(p.block.Y()) + 1, float32(p.block.Z()) + 0.5}.
		Sub(feet.Add(mgl32.Vec3{0, eyeHeight, 0}))
	yaw = float32(math.Atan2(float64(-d.X()), float64(d.Z())) * 180 / math.Pi)
	pitch = float32(-math.Atan2(float64(d.Y()), math.Hypot(float64(d.X()), float64(d.Z()))) * 180 / math.Pi)
	return yaw, pitch
}

func (p *PlaceCrystal) walk(a Actuator) (arrived bool, err error) {
	if p.nav == nil {
		above := protocol.BlockPos{p.block.X(), p.block.Y() + 1, p.block.Z()}
		if name, known := p.world.Block(above); known && name != "air" {
			return false, errCrystalBlocked
		}
		stand, ok := standNear(p.world, above, a.Pose(), crystalClear)
		if !ok {
			return false, fmt.Errorf("%w: no standing spot clear of the crystal", errReach)
		}
		p.nav = newNavigator(p.world, stand, arriveSlack)
	}
	switch st, err := p.nav.step(a); st {
	case Running:
		return false, nil
	case Done:
		return true, nil
	default:
		return false, fmt.Errorf("%w: getting to the crystal's block: %w", errReach, err)
	}
}

func (p *PlaceCrystal) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	snap := p.self()
	if err := end(snap); err != nil {
		return Failed, err
	}
	// The stack shrinking is the server's answer: a crystal is an entity, so
	// no block appears to confirm it.
	if p.clicked && count(snap, crystalItem) < p.held {
		p.placed = true
		return Done, nil
	}
	if !p.arrived {
		arrived, err := p.walk(a)
		if err != nil {
			return Failed, err
		}
		if !arrived {
			return Running, nil
		}
		p.arrived = true
	}
	pose := a.Pose()
	yaw, pitch := p.aim(pose.Feet)
	if !p.clicked && p.aimed >= crystalAimTicks {
		clicker, ok := a.(blockClicker)
		if !ok {
			return Failed, errors.New("this unit cannot click blocks")
		}
		p.held = count(snap, crystalItem)
		err := clicker.ClickBlock(p.block, crystalFace, mgl32.Vec3{0.5, 1, 0.5}, crystalItem)
		switch {
		case err == nil:
			p.clicked = true
		case errors.Is(err, act.ErrItemMoving):
		default:
			return Failed, err
		}
	}
	if p.waited++; p.waited >= answerTicks {
		return Failed, errNoCrystalPlaced
	}
	p.aimed++
	if err := a.Tick(act.Input{Yaw: yaw, Pitch: pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}
