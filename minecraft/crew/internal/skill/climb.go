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
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

// climbMax bounds the pillar a trapped unit builds before it gives up.
const climbMax = 8

const (
	// climbReach is how far to either side a trapped unit looks for a better
	// column to pillar in, and climbSpots how many of those it can walk to it
	// judges.
	climbReach  = 8
	climbSpots  = 32
	climbArrive = 0.4
)

var errClimbNoBlocks = errors.New("trapped with no walking path and out of blocks to climb with")

// Climbing when no height helps only strands the unit at the top of a pillar,
// from which the next attempt would climb again.
var errClimbNoHelp = fmt.Errorf("no walking path from here or from any height up to %d blocks above", climbMax)

// A jump under a roof two blocks up never rises far enough to put a block under
// the unit's feet, and a block placed there while it stands in the cell is
// refused, so more tries would only wait it out.
var errClimbNoHeadroom = errors.New("no headroom to jump and place a block")

// climber lifts a unit that has no walking path to its goal, as one knocked
// into a cave under its stair: it jumps, places a block under its feet at the
// top of the jump and lands on it, until a walking path exists.
type climber struct {
	world path.Blocks
	self  func() belief.Snapshot
	goal  protocol.BlockPos

	built  int
	rising bool
	placed bool
	// moving is set while the blocks are still on their way to the hotbar.
	moving  bool
	waited  int
	grace   int
	tries   int
	cell    protocol.BlockPos
	item    string
	settled int
	// block and height make this a scaffold pillar: a set number of one kind
	// of block, whether or not a walking path turns up on the way.
	block  string
	height int
	// record is called before each block is sent to the server.
	record func(protocol.BlockPos, string) error
	// noWay is why the unit's first column was no good, spots are the columns
	// still to try in its place, and nav walks to the one chosen.
	noWay   error
	spots   []protocol.BlockPos
	tried   int
	seeking bool
	nav     *navigator
	// besideFirst tries columns beside a side before those out in the open,
	// for a walk home from a pit; a goal in the middle of a room needs the
	// open ones.
	besideFirst bool
	// centring counts the ticks spent walking to the middle of the cell.
	centring int
	log      Logger
	// brk is the break under way on a block in the unit's way, and dug says one
	// has been started, which is what proves the unit was walled in by them.
	brk cellBreak
	dug bool
	// traps holds off a climb from where the last ones failed. from is where
	// this one began, and waiting says why it is holding.
	traps   *TrapMemory
	from    protocol.BlockPos
	begun   bool
	waiting string
	looked  int
}

// step does one tick of the climb. done says a walking path now exists.
func (c *climber) step(a Actuator) (done bool, err error) {
	if !c.begun {
		c.from, c.begun = cellOf(a.Pose().Feet), true
	}
	done, err = c.advance(a)
	// A scaffold pillar is not a way out of anything.
	switch {
	case c.height > 0:
	case err != nil:
		c.traps.failed(c.self().Dimension, c.from, c.headAt(c.from), err)
	case done:
		c.traps.cleared()
	}
	return done, err
}

func (c *climber) advance(a Actuator) (done bool, err error) {
	p := a.Pose()
	idle := act.Input{Yaw: p.Yaw, Pitch: 90}
	if !c.rising {
		if c.brk.name != "" {
			return false, c.dig(a, p)
		}
		if c.height > 0 {
			if c.built >= c.height && p.OnGround {
				return true, nil
			}
		} else if c.waiting != "" && c.looked < trapLook {
			// Held below without a search until the next look is due.
			c.looked++
		} else if _, e := path.FindFromPos(c.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), c.goal, 0); e == nil || errors.Is(e, path.ErrOnlyOut) {
			// Out of a hazard is a walk too, and the pillar can wait for it.
			return true, nil
		}
		if c.height == 0 && c.built >= climbMax {
			return false, fmt.Errorf("still no path after climbing %d blocks", c.built)
		}
		if c.nav != nil {
			st, err := c.nav.step(a)
			var te tickError
			switch {
			case errors.As(err, &te):
				return false, te.err
			case st == Running:
				return false, nil
			}
			// Arrived or not, the column the unit is in now is judged afresh.
			c.nav = nil
			return false, c.tick(a, idle)
		}
		if !p.OnGround || p.Carry.Len() > settledSpeed {
			if c.settled++; c.settled > waitTicks {
				return false, errors.New("never settled on the ground")
			}
			return false, c.tick(a, idle)
		}
		// Every centring nudge leaves momentum to shed, so only an unbroken
		// wait counts.
		c.settled = 0
		// A jump cannot free a unit from a block its head is inside: the model
		// lets it rise through what it already overlaps and the server does not.
		if c.height == 0 {
			pos, in, err := c.inWay(p)
			// The hold comes first, as a break the server refused is a failure
			// like any other.
			if c.built == 0 && c.hold(cellOf(p.Feet)) {
				return false, c.tick(a, idle)
			}
			if in {
				c.startDig(a, p, pos)
				return false, c.dig(a, p)
			}
			if err != nil {
				return false, err
			}
		}
		item, ok := c.block, c.block != ""
		if !ok {
			item, ok = bridgeBlock(c.self())
		}
		if !ok {
			return false, errClimbNoBlocks
		}
		// Off the middle of its cell the unit reaches under the next column,
		// whose ledge would stop the jump.
		mid := centre(cellOf(p.Feet))
		dx, dz := float64(mid.X()-p.Feet.X()), float64(mid.Z()-p.Feet.Z())
		if math.Hypot(dx, dz) > shelterCentred && c.centring < shelterCentreTicks {
			c.centring++
			yaw, _ := lookAt(eyeOf(p.Feet), mgl32.Vec3{mid.X(), eyeOf(p.Feet).Y(), mid.Z()})
			return false, c.tick(a, act.Input{Forward: 1, Sneak: true, Yaw: yaw, Pitch: p.Pitch})
		}
		c.item, c.cell, c.centring = item, cellOf(p.Feet), 0
		if c.height == 0 && c.built == 0 {
			if !c.seeking {
				err := c.rootIn(c.cell)
				if err == nil {
					err = c.wayUp(c.cell)
				}
				if err != nil {
					if c.noWay == nil {
						c.noWay, c.spots = err, c.spotsNear(c.cell)
					}
					c.seeking = true
				}
			}
			if c.seeking {
				return false, c.seek(a, p, idle)
			}
		}
		c.rising, c.placed, c.moving, c.waited, c.grace = true, false, false, 0, 0
		idle.Jump = true
		return false, c.tick(a, idle)
	}

	c.waited++
	if p.OnGround && c.waited > 1 {
		name, _ := c.world.Block(c.cell)
		switch {
		case name == c.item:
			c.built++
			c.rising, c.tries = false, 0
		case c.placed && c.grace < placeGrace:
			c.grace++
		default:
			if c.tries++; c.tries >= placeTries {
				c.note("climb_place_failed", p)
				if c.roofed() {
					return false, errClimbNoHeadroom
				}
				return false, errors.New("the server did not place the block")
			}
			c.rising = false
		}
	} else if c.waited > riseWait {
		return false, errors.New("jump did not land")
	}
	if c.rising && !c.placed && !p.OnGround && p.Feet.Y() >= float32(c.cell.Y())+1+placeClearance {
		if c.record != nil {
			if err := c.record(c.cell, c.item); err != nil {
				return false, err
			}
		}
		switch err := a.PlaceBlock(c.cell, c.item); {
		case err == nil:
			c.placed = true
			c.note("climb_place_sent", p)
		case errors.Is(err, act.ErrItemMoving):
			c.moving = true
		default:
			c.note("climb_place_error", p)
			return false, err
		}
	}
	// In a vine's cell the unit climbs only while the jump is held. Holding it
	// under a roof keeps the unit off the ground for good, and holding it while
	// the blocks travel carries the unit past where it can place them.
	idle.Jump = c.rising && !c.placed && !c.moving && !p.OnGround && !c.roofed()
	return false, c.tick(a, idle)
}

// rootIn says why a pillar cannot start in cell: the server puts no block into
// a plant the unit stands in, and the plant may be somebody's to keep.
func (c *climber) rootIn(cell protocol.BlockPos) error {
	if name, known := c.world.Block(cell); known && shape.Plant(name) {
		return fmt.Errorf("trapped standing in %s, with no clear cell to climb from", name)
	}
	return nil
}

// wayUp says whether a pillar from cell could ever reach a walking path to the
// goal, judged before the first block is spent.
func (c *climber) wayUp(cell protocol.BlockPos) error {
	for h := int32(1); h <= climbMax; h++ {
		if name, known := c.world.Block(protocol.BlockPos{cell.X(), cell.Y() + h + 1, cell.Z()}); known && !path.Passable(name) {
			if h == 1 {
				return errClimbNoHeadroom
			}
			break
		}
		top := raised{Blocks: c.world, base: cell, height: h, item: c.item}
		mid := centre(cell)
		if _, err := path.FindFromPos(top, mid.X(), float32(cell.Y()+h), mid.Z(), c.goal, 0); err == nil {
			return nil
		}
	}
	return errClimbNoHelp
}

// spotsNear lists the cells around at that a pillar might do better from, the
// most open above first, as a roof is what usually rules a column out, and then
// the nearest. With besideFirst those beside a side take turns with those out in
// the open, a side one first: the way out of a pit is usually up a wall, and the
// walls must not use up the tries where it is up a ledge instead.
func (c *climber) spotsNear(at protocol.BlockPos) []protocol.BlockPos {
	type spot struct {
		cell       protocol.BlockPos
		open, away int32
		// inOpen is set for a cell with no side by it, when sides count, and
		// turn is its place among the cells alike in that and in open.
		inOpen, turn int
	}
	var found []spot
	for dx := int32(-climbReach); dx <= climbReach; dx++ {
		for dz := int32(-climbReach); dz <= climbReach; dz++ {
			for dy := int32(-2); dy <= 2; dy++ {
				cell := protocol.BlockPos{at.X() + dx, at.Y() + dy, at.Z() + dz}
				// A slab underfoot can be stood on but not built into.
				name, _ := c.world.Block(cell)
				if cell == at || !shape.Empty(name) || shape.Plant(name) || !path.Standable(c.world, cell) {
					continue
				}
				s := spot{cell: cell, away: dx*dx + dy*dy + dz*dz, inOpen: 1}
				for _, d := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					if c.besideFirst && c.isSide(protocol.BlockPos{cell.X() + d[0], cell.Y(), cell.Z() + d[1]}) {
						s.inOpen = 0
					}
				}
				for ; s.open < climbMax; s.open++ {
					name, known := c.world.Block(protocol.BlockPos{cell.X(), cell.Y() + 2 + s.open, cell.Z()})
					if !known || !path.Passable(name) {
						break
					}
				}
				found = append(found, s)
			}
		}
	}
	slices.SortStableFunc(found, func(p, q spot) int {
		return cmp.Or(cmp.Compare(q.open, p.open), cmp.Compare(p.away, q.away))
	})
	if c.besideFirst {
		turns := map[[2]int32]int{}
		for i, s := range found {
			key := [2]int32{s.open, int32(s.inOpen)}
			found[i].turn = turns[key]
			turns[key]++
		}
		slices.SortStableFunc(found, func(p, q spot) int {
			return cmp.Or(cmp.Compare(q.open, p.open), cmp.Compare(p.turn, q.turn), cmp.Compare(p.inOpen, q.inOpen))
		})
	}
	out := make([]protocol.BlockPos, 0, len(found))
	for _, s := range found {
		out = append(out, s.cell)
	}
	return out
}

// isSide says whether the block at p is one a unit can safely pillar against.
func (c *climber) isSide(p protocol.BlockPos) bool {
	name, known := c.world.Block(p)
	return known && !path.Passable(name) && !path.Harmful(name) && !path.Water(name) && name != "web"
}

// seek tries one spot a tick, as each costs several path searches, and sets off
// for the first the unit can walk to and climb out from. One it cannot walk to
// does not count against the tries: a sealed room next door can hold any number
// of them.
func (c *climber) seek(a Actuator, p act.Pose, idle act.Input) error {
	if len(c.spots) == 0 || c.tried >= climbSpots {
		return c.noWay
	}
	spot := c.spots[0]
	c.spots = c.spots[1:]
	if _, err := path.FindFromPos(c.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), spot, 0); err == nil {
		c.tried++
		if c.wayUp(spot) == nil {
			c.nav, c.seeking = newNavigator(c.world, spot, climbArrive), false
		}
	}
	return c.tick(a, idle)
}

// raised is the world as it would be with the pillar built.
type raised struct {
	path.Blocks
	base   protocol.BlockPos
	height int32
	item   string
}

func (r raised) holds(p protocol.BlockPos) bool {
	return p.X() == r.base.X() && p.Z() == r.base.Z() && p.Y() >= r.base.Y() && p.Y() < r.base.Y()+r.height
}

func (r raised) Block(p protocol.BlockPos) (string, bool) {
	if r.holds(p) {
		return r.item, true
	}
	return r.Blocks.Block(p)
}

// State keeps the shapes of the blocks around the pillar, which a wrapper
// naming blocks alone would lose.
func (r raised) State(p protocol.BlockPos) (string, map[string]any, bool) {
	if s, ok := r.Blocks.(path.States); ok && !r.holds(p) {
		return s.State(p)
	}
	name, known := r.Block(p)
	return name, nil, known
}

// roofed says whether the cell above the unit's head is known to be solid.
// An unloaded cell is not a roof: the failure then stays the unexplained one.
func (c *climber) roofed() bool {
	name, known := c.world.Block(protocol.BlockPos{c.cell.X(), c.cell.Y() + 2, c.cell.Z()})
	return known && !path.Passable(name)
}

func (c *climber) tick(a Actuator, in act.Input) error { return a.Tick(in) }

// note logs where a placement stood, so a block the server never confirms
// can be told from one that was never sent. Heights only: no coordinates.
func (c *climber) note(event string, p act.Pose) {
	if c.log == nil {
		return
	}
	name, known := c.world.Block(c.cell)
	above, _ := c.world.Block(protocol.BlockPos{c.cell.X(), c.cell.Y() + 2, c.cell.Z()})
	c.log.Info(event, map[string]any{
		"above": above,
		"built": c.built, "feet_y": p.Feet.Y(), "cell_y_offset": float32(c.cell.Y()) - p.Feet.Y(),
		"on_ground": p.OnGround, "waited": c.waited, "tries": c.tries, "cell": name, "known": known, "item": c.item,
	})
}
