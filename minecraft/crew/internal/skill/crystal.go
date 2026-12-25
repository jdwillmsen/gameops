package skill

import (
	"context"
	"errors"
	"fmt"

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
)

var errNoCrystalPlaced = errors.New("the server did not take the crystal")

// PlaceCrystal walks to a block of the End's exit portal and sets an end
// crystal on it, as a player does: four of them bring the dragon back, which
// no console command can.
type PlaceCrystal struct {
	self  func() belief.Snapshot
	block protocol.BlockPos

	ap      approach
	arrived bool
	held    int
	clicked bool
	waited  int
	placed  bool
}

// NewPlaceCrystal sets a crystal on top of block.
func NewPlaceCrystal(world path.Blocks, self func() belief.Snapshot, block protocol.BlockPos) Skill {
	above := protocol.BlockPos{block.X(), block.Y() + 1, block.Z()}
	return &PlaceCrystal{self: self, block: block, ap: approach{world: world, target: above}}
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
func (p *PlaceCrystal) Resume() { p.arrived, p.ap.nav = false, nil }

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
		arrived, st, err := p.ap.step(a)
		if st == Failed {
			return Failed, err
		}
		if !arrived {
			return Running, nil
		}
		p.arrived = true
	}
	if !p.clicked {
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
	pose := a.Pose()
	if err := a.Tick(act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}
