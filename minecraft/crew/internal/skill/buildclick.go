package skill

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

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

// levelApart keeps a unit placing a piston clear of its column.
const levelApart = 2

// levelPlaced says the block turns to face a unit that looks down on it from
// well above, whatever the click asked for.
func levelPlaced(c BuildCell) bool {
	if c.Block != "piston" && c.Block != "sticky_piston" {
		return false
	}
	facing, ok := stateInt(c.States["facing_direction"])
	return ok && facing >= 2
}

// stepLevel walks the unit down beside the cell before a piston is placed. It
// reports false once the unit is low enough, or when nowhere low enough can be
// walked to, which leaves the read-back of the states to judge.
func (b *Build) stepLevel(a Actuator, c BuildCell) (outcome, bool) {
	pose := a.Pose()
	if pose.Feet.Y() <= float32(c.Pos.Y())+0.25 {
		b.nav = nil
		return outcome{}, false
	}
	if b.nav == nil {
		stand, ok := standLevel(b.world, c.Pos, pose)
		if !ok {
			return outcome{}, false
		}
		b.nav = newNavigator(b.world, stand, arriveSlack)
	}
	if st, _ := b.nav.step(a); st == Running {
		return outcome{st: Running}, true
	}
	b.nav = nil
	return outcome{}, false
}

// standLevel is the nearest cell the unit can walk to that is beside t, no
// higher than it and within reach of it.
func standLevel(world path.Blocks, t protocol.BlockPos, pose act.Pose) (protocol.BlockPos, bool) {
	var found []protocol.BlockPos
	for dx := int32(-placeSpan); dx <= placeSpan; dx++ {
		for dz := int32(-placeSpan); dz <= placeSpan; dz++ {
			if math.Hypot(float64(dx), float64(dz)) < levelApart {
				continue
			}
			for dy := int32(-2); dy <= 0; dy++ {
				c := protocol.BlockPos{t.X() + dx, t.Y() + dy, t.Z() + dz}
				if centre(t).Sub(standEye(c)).Len() <= placeReach-arriveSlack && path.Standable(world, c) {
					found = append(found, c)
				}
			}
		}
	}
	slices.SortFunc(found, func(p, q protocol.BlockPos) int {
		return cmp.Compare(centre(p).Sub(pose.Feet).LenSqr(), centre(q).Sub(pose.Feet).LenSqr())
	})
	for _, c := range found[:min(len(found), 8)] {
		if _, err := path.FindFromPos(world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c, 0); err == nil {
			return c, true
		}
	}
	return protocol.BlockPos{}, false
}

// maxWaits bounds how often a cell waits for the cell it is clicked against.
const maxWaits = 2

func (b *Build) pending(at protocol.BlockPos) bool {
	cells := slices.Concat(b.queue, b.deferred, b.doors)
	if b.perch != nil {
		cells = append(cells, b.perch.held...)
	}
	for _, i := range cells {
		if b.spec.Cells[i].Pos == at {
			return true
		}
	}
	return false
}

// clickCell places the current cell by its recipe and waits to see it.
func (b *Build) clickCell(a Actuator, c BuildCell, r place.Recipe) outcome {
	clicker, ok := a.(blockClicker)
	if !ok {
		return outcome{st: Failed, err: errors.New("the actuator cannot click a chosen face")}
	}
	if !b.click.clicked && levelPlaced(c) {
		// From a pillar there is no stepping down: the cell waits for the unit
		// to be on the ground again.
		if b.perched() {
			if a.Pose().Feet.Y() > float32(c.Pos.Y())+0.25 {
				return b.giveUp(a, errReach)
			}
		} else if o, moving := b.stepLevel(a, c); moving {
			return o
		}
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
			// A support that is itself still waiting is worth another turn,
			// but only so often: two cells can wait on each other.
			if b.waits[b.cur] < maxWaits && b.pending(at) {
				if b.waits == nil {
					b.waits = map[int]int{}
				}
				b.waits[b.cur]++
				if b.perched() {
					b.perch.held = append(b.perch.held, b.cur)
				} else {
					b.deferred = append(b.deferred, b.cur)
				}
				b.stage = bsPick
				return next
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
