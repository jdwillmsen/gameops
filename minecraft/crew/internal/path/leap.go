package path

import "github.com/sandertv/gophertunnel/minecraft/protocol"

const (
	// leapCost is above the two cells covered, so a walk as short is taken
	// instead.
	leapCost = 2.5
	// jumpHead is how far above the takeoff the body reaches at the top of a
	// jump.
	jumpHead = 1.25 + bodyH
)

// leaps are the running jumps over a gap one cell wide, straight ahead, onto a
// ledge level with the unit or one block up. One is offered only where the
// gap cannot simply be walked and missing it does no harm.
func leaps(v *view, at *node) []move {
	// A unit off towards a corner of its cell would take off askew.
	if abs32(at.x-centre(at.pos.X())) > 0.25 && abs32(at.z-centre(at.pos.Z())) > 0.25 {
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
		if !ok {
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
		if clear && v.harmlessFall(gx, gz, at.y) && v.harmlessFall(lx+d[0], lz+d[1], y) {
			out = append(out, move{to, y, leapCost})
		}
	}
	return out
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
