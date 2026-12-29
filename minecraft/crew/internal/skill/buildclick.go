package skill

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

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
	// recipe is the one in use, settled on until the click is sent.
	recipe  place.Recipe
	looked  int
	clicked bool
	waited  int
	// silent counts the ticks since the click with nothing shown.
	silent int
	// left is the further clicks that were wanting when the last one was sent,
	// and clicks counts those sent.
	left, clicks int
}

var errNotPlaced = errors.New("the server did not place the block")

// tableRecipe is the click that gives a cell its states.
func tableRecipe(c BuildCell) (place.Recipe, bool) { return blueprint.Recipe(c.Block, c.States) }

// clickRecipe is the click that lays a cell plain placing cannot.
func clickRecipe(c BuildCell) (place.Recipe, bool) {
	if blueprint.Crop(c.Block) && len(c.States) == 0 {
		return sow, true
	}
	return tableRecipe(c)
}

func (b *Build) clickWith(i int, r place.Recipe) {
	if b.recipes == nil {
		b.recipes = map[int]place.Recipe{}
	}
	b.recipes[i] = r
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

// clickFor is the recipe to use at a cell as the world stands. A stair or slab
// with nothing where its recipe clicks takes the side of a neighbour, at the
// height that gives its half; facing still follows the look.
func clickFor(world path.Blocks, block string, states map[string]any, r place.Recipe, at protocol.BlockPos) (place.Recipe, bool) {
	solid := func(r place.Recipe) bool {
		name, known := world.Block(supportAt(r, at))
		return known && !path.Passable(name) && (r.Soil == "" || name == r.Soil)
	}
	if solid(r) {
		return r, true
	}
	half := strings.HasSuffix(block, "_slab") && !strings.Contains(block, "double")
	if !half && !strings.HasSuffix(block, "_stairs") {
		return r, false
	}
	height := float32(0.25)
	if upside, ok := stateInt(states["upside_down_bit"]); ok && upside != 0 || states["minecraft:vertical_half"] == "top" {
		height = 0.75
	}
	for _, side := range besides[1:] {
		if !solid(side) {
			continue
		}
		side.Hit[1], side.Yaw, side.Pitch = height, r.Yaw, r.Pitch
		return side, true
	}
	return r, false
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
	return firstWalkable(world, pose, found[:min(len(found), 8)])
}

// maxWaits bounds how often a cell waits for the cell it is clicked against.
const maxWaits = 2

// wait counts a turn the current cell has waited for its support.
func (b *Build) wait() {
	if b.waits == nil {
		b.waits = map[int]int{}
	}
	b.waits[b.cur]++
}

func (b *Build) pending(at protocol.BlockPos) bool {
	cells := slices.Concat(b.queue, b.deferred, b.last)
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
	// Soil can turn back while the unit walks over, looks, or waits for the
	// server's answer to the seed, so what was lost is laid before the crop. A
	// crop already up is left to be counted.
	if blueprint.Crop(c.Block) && !b.matches(c) {
		if again := b.lost(); len(again) > 0 {
			b.queue = append(b.bedByBed(append(again, b.cur)), b.queue...)
			b.stage = bsPick
			return next
		}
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
	if !b.click.clicked {
		b.click.recipe, _ = clickFor(b.world, c.Block, c.States, r, c.Pos)
	}
	r = b.click.recipe
	item, block := b.lays(c)
	at := supportAt(r, c.Pos)
	// A click on a chest, hopper or furnace opens it unless the unit sneaks.
	if name, known := b.world.Block(at); known && act.Interactive(name) {
		r.Sneak = true
	}
	look := act.Input{Yaw: float32(r.Yaw), Pitch: float32(r.Pitch), Sneak: r.Sneak}
	ck := &b.click
	// A refused cell's block can still turn up, and is not clicked for again.
	if !ck.clicked && b.refused[b.cur] > 0 {
		if name, known := b.world.Block(c.Pos); known && (name == block || grassed(block, name)) {
			return b.verify(c)
		}
	}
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
			// An early try spends none of it.
			if !b.tried[b.cur] || b.early {
				return b.giveUp(a, act.ErrNoSupport)
			}
			// A support that is itself still waiting is worth another turn,
			// but only so often: two cells can wait on each other.
			if b.waits[b.cur] < maxWaits && b.pending(at) {
				b.wait()
				if b.perched() {
					b.perch.held = append(b.perch.held, b.cur)
				} else {
					b.deferred = append(b.deferred, b.cur)
				}
				b.stage = bsPick
				return next
			}
			bump(&b.rep.SkippedState, b.cell().Block)
			b.stage = bsPick
			return next
		}
		if ck.looked >= lookTicks {
			switch err := clicker.ClickBlock(at, faces[r.Face].face, mgl32.Vec3(r.Hit), item); {
			case errors.Is(err, act.ErrItemMoving):
			// The last seed can be eaten, or spent on a click not yet shown,
			// since the cell was read: reading it again fetches another or
			// leaves it out.
			case errors.Is(err, act.ErrNoItem) && blueprint.Crop(c.Block) && b.reread < maxClears:
				b.reread++
				b.click, b.stage = clickState{}, bsRead
				return next
			case err != nil:
				return outcome{st: Failed, err: fmt.Errorf("placing %s: %w", c.Block, err)}
			default:
				ck.clicked = true
			}
		}
		ck.looked++
	}
	if ck.clicked {
		if name, known := b.world.Block(c.Pos); known && (name == block || grassed(block, name)) {
			return b.verify(c)
		}
		// Only a block with a shape is refused for what stands in its cell.
		if blocksBody(item) && !b.atOnce && b.unfilled(c.Pos) {
			if ck.silent++; ck.silent > silentTicks {
				return b.giveUp(a, errNotPlaced)
			}
		}
	}
	// A server can swallow a seed's click without a word; a second one on a cell
	// already sown does nothing.
	if ck.clicked && ck.waited == confirmTicks && blueprint.Crop(c.Block) {
		ck.clicked = false
	}
	if ck.waited++; ck.waited > answerTicks {
		// A seed refused because its soil went for good leaves only its cell.
		if blueprint.Crop(c.Block) && b.unsoiled(c) {
			bump(&b.rep.SkippedState, b.cell().Block)
			b.stage = bsPick
			return next
		}
		return outcome{st: Failed, err: fmt.Errorf("placing %s: %w", c.Block, errNotPlaced)}
	}
	if err := a.Tick(look); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}
