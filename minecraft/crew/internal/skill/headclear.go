package skill

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

// inWay is the block the unit has to break before it can jump: the one its head
// is inside, and then, once it has had to dig for its head, one right over it
// that rules the column out. It errs for a block it may not break.
func (c *climber) inWay(p act.Pose) (protocol.BlockPos, bool, error) {
	at := cellOf(p.Feet)
	head, over := up(at, 1), up(at, 2)
	pos := head
	if !c.filled(head) {
		if !c.dug || !c.filled(over) || c.wayUp(at) != errClimbNoHeadroom {
			return protocol.BlockPos{}, false, nil
		}
		pos = over
	}
	if !mayClear(c.world, pos) {
		name, _ := c.world.Block(pos)
		return pos, false, fmt.Errorf("%s is in the way of a jump and may not be broken", name)
	}
	return pos, true, nil
}

// filled says a whole block stands at pos. Thinner shapes, as a ladder or a
// door, share a cell with a body without holding it.
func (c *climber) filled(pos protocol.BlockPos) bool {
	name, known := c.world.Block(pos)
	if !known || path.Passable(name) || path.Water(name) {
		return false
	}
	boxes := path.NewSolid(c.world).Shape(pos)
	return len(boxes) == 1 && boxes[0] == shape.Full()
}

// mayClear says the block at pos is one a unit may break to get out, and only
// where nothing would flood or fall into the space, and nothing that may be
// somebody's stands on the block and would come off with it.
func mayClear(world path.Blocks, pos protocol.BlockPos) bool {
	name, known := world.Block(pos)
	if !known || !clearable(name) {
		return false
	}
	for _, d := range [6][3]int32{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}} {
		n, known := world.Block(protocol.BlockPos{pos.X() + d[0], pos.Y() + d[1], pos.Z() + d[2]})
		if !known || liquidKind(n) != "" || standsInWater(n) {
			return false
		}
		if d[1] == 1 && (isFalling(n) || n != "air" && !clearable(n)) {
			return false
		}
	}
	return true
}

// clearable says a block of this kind may be broken: the land itself, leaves,
// or what units build with. Anything else may be somebody's.
func clearable(name string) bool {
	// Ice leaves water behind it.
	return !unbreakableBlocks[name] && liquidKind(name) == "" && name != "ice" && name != "obsidian" &&
		(isGround(name) || isLeaves(name) || slices.Contains(bridgeBlocks, name))
}

// standsInWater names blocks that only exist in water, which therefore comes
// with them. Water sharing the cell of any other block is not in the world
// model.
func standsInWater(name string) bool {
	switch name {
	case "seagrass", "kelp", "bubble_column", "sea_pickle", "conduit":
		return true
	}
	return strings.Contains(name, "coral")
}

func (c *climber) startDig(a Actuator, p act.Pose, pos protocol.BlockPos) {
	name, _ := c.world.Block(pos)
	c.brk, c.dug = cellBreak{pos: pos, name: name}, true
	c.waiting = ""
	if tool, _, ok := bestPickaxe(c.self(), 0); ok {
		// Refused, the break is still worth trying by hand.
		_ = a.SelectHotbar(tool.Slot, tool)
	}
	if c.log != nil {
		c.log.Info("climb_clearing", map[string]any{"block": name, "above_feet": pos.Y() - cellOf(p.Feet).Y()})
	}
}

// dig does one tick of the break under way.
func (c *climber) dig(a Actuator, p act.Pose) error {
	// What is round the block can change while it is being broken.
	if name, _ := c.world.Block(c.brk.pos); name == c.brk.name && !mayClear(c.world, c.brk.pos) {
		c.stop(a)
		return fmt.Errorf("%s in the way of a jump may no longer be broken", name)
	}
	done, err := driveBreak(c.world, &c.brk, a, p)
	if err != nil {
		// Not every caller stops a skill that failed by itself.
		c.stop(a)
		return fmt.Errorf("breaking %s in the way of a jump: %w", c.brk.name, err)
	}
	if done {
		c.brk = cellBreak{}
		return a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch})
	}
	return nil
}

// stop releases the server's break session when the climb is abandoned.
func (c *climber) stop(a Actuator) {
	if c.brk.open {
		c.brk.open = false
		_ = abortBreak(a, a.Pose(), c.brk.pos)
	}
}

func (c *climber) headAt(at protocol.BlockPos) string {
	name, _ := c.world.Block(up(at, 1))
	return name
}

// hold says the climb is still to wait out the last ones that failed here. The
// unit stays on its task, looking now and then for a way that has opened.
func (c *climber) hold(at protocol.BlockPos) bool {
	left, why := c.traps.held(c.self().Dimension, at, c.headAt(at))
	if left <= 0 {
		c.waiting = ""
		return false
	}
	if c.waiting == "" || c.looked >= trapLook {
		c.looked = 0
	}
	c.waiting = "trapped, waiting to try again: " + why
	if c.traps.say() && c.log != nil {
		c.log.Info("trap_backoff", map[string]any{"reason": why, "failures": c.traps.fails, "wait_seconds": int(left.Seconds())})
	}
	return true
}
