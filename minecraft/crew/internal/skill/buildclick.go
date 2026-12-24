package skill

import (
	"errors"
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// lookTicks is how many inputs carry a recipe's look and sneak before its
// click: the server reads both off the inputs, and a sneak takes a few to
// register.
const lookTicks = 4

// blockClicker is implemented by an actuator that can click a chosen face.
type blockClicker interface {
	ClickBlock(against protocol.BlockPos, face int32, hit mgl32.Vec3, item string) error
}

// faces maps the table's side names to the support's offset from the placed
// cell and to the protocol's face index.
var faces = map[string]struct {
	off  [3]int32
	face int32
}{
	"bottom": {[3]int32{0, -1, 0}, 0},
	"top":    {[3]int32{0, 1, 0}, 1},
	"north":  {[3]int32{0, 0, -1}, 2},
	"south":  {[3]int32{0, 0, 1}, 3},
	"west":   {[3]int32{-1, 0, 0}, 4},
	"east":   {[3]int32{1, 0, 0}, 5},
}

type clickState struct {
	looked  int
	clicked bool
	waited  int
}

// tableRecipe is the click that gives a cell its states. A recipe that needs
// the unit above or below the cell is not one this skill can follow, and the
// second half of a two-part block is placed by the first.
func tableRecipe(c BuildCell) (place.Recipe, bool) {
	for _, half := range []string{"upper_block_bit", "head_piece_bit"} {
		if v, ok := c.States[half]; ok && !sameState(v, false) {
			return place.Recipe{}, false
		}
	}
	r, ok := place.Lookup(c.Block, c.States)
	if !ok || r.Stand != "" {
		return place.Recipe{}, false
	}
	if _, known := faces[r.Support]; !known {
		return place.Recipe{}, false
	}
	if _, known := faces[r.Face]; !known {
		return place.Recipe{}, false
	}
	return r, true
}

// besides is the click, for each side a cell can be built against, in the
// order tried.
var besides = []place.Recipe{
	{Support: "bottom", Face: "top", Hit: [3]float32{0.5, 1, 0.5}},
	{Support: "north", Face: "south", Hit: [3]float32{0.5, 0.5, 1}},
	{Support: "south", Face: "north", Hit: [3]float32{0.5, 0.5, 0}},
	{Support: "west", Face: "east", Hit: [3]float32{1, 0.5, 0.5}},
	{Support: "east", Face: "west", Hit: [3]float32{0, 0.5, 0.5}},
}

func supportAt(r place.Recipe, at protocol.BlockPos) protocol.BlockPos {
	off := faces[r.Support].off
	return protocol.BlockPos{at.X() + off[0], at.Y() + off[1], at.Z() + off[2]}
}

// againstInteractive is the click for a cell whose only neighbours open a
// window when clicked, which the plain placement never touches: a sneaking
// click places against them instead.
func (b *Build) againstInteractive(a Actuator, at protocol.BlockPos) (place.Recipe, bool) {
	if _, ok := a.(blockClicker); !ok {
		return place.Recipe{}, false
	}
	for _, r := range besides {
		if name, known := b.world.Block(supportAt(r, at)); known && !path.Passable(name) && act.Interactive(name) {
			r.Sneak = true
			return r, true
		}
	}
	return place.Recipe{}, false
}

// supported says the block a recipe clicks is there to be clicked.
func (b *Build) supported(r place.Recipe, at protocol.BlockPos) bool {
	name, known := b.world.Block(at)
	if !known || path.Passable(name) || r.Soil != "" && name != r.Soil {
		return false
	}
	// A click on a chest or a door opens it unless the unit sneaks.
	return true
}

// clickCell places the current cell by its recipe and waits to see it.
func (b *Build) clickCell(a Actuator, c BuildCell, r place.Recipe) outcome {
	clicker, ok := a.(blockClicker)
	if !ok {
		return outcome{st: Failed, err: errors.New("the actuator cannot click a chosen face")}
	}
	at := supportAt(r, c.Pos)
	// A click on a chest, hopper or furnace opens it unless the unit sneaks.
	if name, known := b.world.Block(at); known && act.Interactive(name) {
		r.Sneak = true
	}
	look := act.Input{Yaw: float32(r.Yaw), Pitch: float32(r.Pitch), Sneak: r.Sneak}
	ck := &b.click
	if !ck.clicked {
		if centre(c.Pos).Sub(eyeOf(a.Pose().Feet)).Len() > placeReach {
			if b.approached {
				return b.giveUp(a, fmt.Errorf("%w: the target is out of reach", errReach))
			}
			b.stage = bsApproach
			return next
		}
		if !b.supported(r, at) {
			// Later cells may be the support, so the cell waits its turn once.
			if !b.tried[b.cur] {
				return b.giveUp(a, act.ErrNoSupport)
			}
			bump(&b.rep.SkippedState, c.Block)
			b.stage = bsPick
			return next
		}
		if ck.looked >= lookTicks {
			switch err := clicker.ClickBlock(at, faces[r.Face].face, mgl32.Vec3(r.Hit), blueprint.Item(c.Block)); {
			case errors.Is(err, act.ErrItemMoving):
			case err != nil:
				return outcome{st: Failed, err: fmt.Errorf("placing %s: %w", c.Block, err)}
			default:
				ck.clicked = true
			}
		}
		ck.looked++
	}
	if ck.clicked {
		if name, known := b.world.Block(c.Pos); known && name == c.Block {
			return b.verify(c)
		}
	}
	if ck.waited++; ck.waited > answerTicks {
		return outcome{st: Failed, err: fmt.Errorf("placing %s: the server did not place the block", c.Block)}
	}
	if err := a.Tick(look); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}
