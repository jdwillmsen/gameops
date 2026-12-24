package path

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	// leapCost is above the two cells covered, so a walk as short is taken
	// instead.
	leapCost = 2.5
	// jumpHead is how far above the takeoff the body reaches at the top of a
	// jump.
	jumpHead = 1.25 + bodyH
	// openGround is how many cells a unit that missed must be able to walk
	// among, fewer being a hole it cannot get out of.
	openGround = 16
)

// leaps are the running jumps over a gap one cell wide, straight ahead, onto a
// ledge level with the unit or one block up. One is offered only where the
// gap cannot simply be walked and missing it does no harm.
func leaps(v *view, at *node) []move {
	// A unit off towards a corner of its cell would take off askew.
	if abs32(at.x-centre(at.pos.X())) > 0.25 && abs32(at.z-centre(at.pos.Z())) > 0.25 {
		return nil
	}
	if v.badTakeoff(at) {
		return nil
	}
	var out []move
	for _, d := range dirs[:4] {
		gx, gz := at.pos.X()+d[0], at.pos.Z()+d[1]
		gap := v.gather(1, centre(gx), centre(gz), centre(gx), centre(gz), floor32(at.y)-1, floor32(at.y))
		if g, ok := groundIn(gap, centre(gx), centre(gz), at.y, stepHeight); ok && g >= at.y-stepHeight-slack {
			continue
		}
		lx, lz := gx+d[0], gz+d[1]
		to, y, ok := v.ledge(lx, lz, at.y)
		if !ok || v.badFooting(to, y) {
			continue
		}
		// The body has to fit over the whole of the flight, from where the
		// unit really stands, rising to the ledge once past the gap.
		x1, z1 := centre(lx), centre(lz)
		bs := v.gather(1, at.x, at.z, x1, z1, floor32(at.y)-1, floor32(at.y+jumpHead))
		clear := true
		for i := 0; i <= 2*samples && clear; i++ {
			f := float32(i) / (2 * samples)
			feet := at.y
			if f > 0.5 {
				feet = y
			}
			clear = clearIn(bs, at.x+(x1-at.x)*f, at.z+(z1-at.z)*f, feet, at.y+jumpHead)
		}
		// A jump that falls short drops into the gap, and one that carries
		// too far goes on past the ledge.
		if clear && v.harmlessFall(gx, gz, at.y) && v.wayOut(gx, gz, at.y) && v.harmlessFall(lx+d[0], lz+d[1], y) {
			out = append(out, move{to, y, leapCost})
		}
	}
	return out
}

// unfit reports whether a block spoils a leap taken from it or onto it: it
// shortens or forbids the jump, is trampled by it, or moves the unit in a way
// the movement model does not know.
func unfit(name string) bool {
	switch name {
	case "honey_block", "web", "soul_sand", "farmland", "slime":
		return true
	}
	return name == "ice" || strings.HasSuffix(name, "_ice")
}

// badFooting reports whether the cell c, stood in at feet height y, or the
// block holding the unit up there, is unfit.
func (v *view) badFooting(c protocol.BlockPos, y float32) bool {
	for _, p := range [...]protocol.BlockPos{c, {c.X(), floor32(y - slack), c.Z()}} {
		if name, _ := v.b.Block(p); unfit(name) {
			return true
		}
	}
	return false
}

// badTakeoff looks a cell each way, as a unit takes off over more than its own
// column.
func (v *view) badTakeoff(at *node) bool {
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if v.badFooting(protocol.BlockPos{at.pos.X() + dx, at.pos.Y(), at.pos.Z() + dz}, at.y) {
				return true
			}
		}
	}
	return false
}

// wayOut reports whether a unit that dropped down the gap from feet height y
// could walk away from where it lands.
func (v *view) wayOut(x, z int32, y float32) bool {
	start, ok := protocol.BlockPos{}, false
	for cy := floor32(y + slack); cy >= floor32(y)-maxDrop && !ok; cy-- {
		start = protocol.BlockPos{x, cy, z}
		_, ok = v.footing(start)
	}
	if !ok {
		return false
	}
	seen := map[protocol.BlockPos]bool{start: true}
	todo := []protocol.BlockPos{start}
	for len(todo) > 0 && len(seen) < openGround {
		c := todo[0]
		todo = todo[1:]
		cy, _ := v.footing(c)
		for _, d := range dirs[:4] {
			tx, tz := c.X()+d[0], c.Z()+d[1]
			cx, cz := centre(c.X()), centre(c.Z())
			end, _, ok := edge(v.around(cx, cz, cy, tx, tz), cx, cz, cy, tx, tz)
			if !ok {
				continue
			}
			to := protocol.BlockPos{tx, floor32(end + slack), tz}
			if _, stands := v.footing(to); stands && !seen[to] {
				seen[to] = true
				todo = append(todo, to)
			}
		}
	}
	return len(seen) >= openGround
}

// under is the cell whose footing holds the unit at n: its own, or for one
// hanging over an edge the nearest its footprint still rests on.
func (v *view) under(n *node) (protocol.BlockPos, float32, bool) {
	var best protocol.BlockPos
	var bestY, bestD float32
	found := false
	for cx := floor32(n.x - halfW + slack); cx <= floor32(n.x+halfW-slack); cx++ {
		for cz := floor32(n.z - halfW + slack); cz <= floor32(n.z+halfW-slack); cz++ {
			c := protocol.BlockPos{cx, n.pos.Y(), cz}
			y, ok := v.footing(c)
			if !ok || abs32(y-n.y) > slack {
				continue
			}
			if d := abs32(centre(cx)-n.x) + abs32(centre(cz)-n.z); !found || d < bestD {
				best, bestY, bestD, found = c, y, d, true
			}
		}
	}
	return best, bestY, found
}

// ledge is the footing in a column that a jump from feet height y can land on.
func (v *view) ledge(x, z int32, y float32) (protocol.BlockPos, float32, bool) {
	for cy := floor32(y+slack) + 1; cy >= floor32(y+slack); cy-- {
		c := protocol.BlockPos{x, cy, z}
		if g, ok := v.footing(c); ok && g >= y-slack && g <= y+jumpRise+slack {
			return c, g, true
		}
	}
	return protocol.BlockPos{}, 0, false
}

// harmlessFall reports whether a unit dropping down a column from feet height
// y comes to rest, unhurt, on something that does not burn it. A wall there
// stops it just as well. An unknown block is no promise of either.
func (v *view) harmlessFall(x, z int32, y float32) bool {
	for cy := floor32(y + slack); cy >= floor32(y)-maxDrop-1; cy-- {
		c := protocol.BlockPos{x, cy, z}
		name, known := v.b.Block(c)
		// Water breaks a fall but strands the unit, which cannot plan its way
		// out of it.
		if !known || Harmful(name) || Water(name) {
			return false
		}
		for _, b := range v.cell(c).boxes {
			if touching(b, centre(x), centre(z)) {
				return y-b.hi[1] <= maxDrop+slack
			}
		}
	}
	return false
}

func abs32(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}
