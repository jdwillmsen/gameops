package path

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

// maxClimb bounds how far up one ladder a move goes, which bounds the cost of
// looking.
const maxClimb = 32

// climbs are the moves up the ladder a unit stands at the foot of, onto each
// ledge it passes. One move covers the whole climb: the cells between hold no
// footing for a search to stop at. Vines are left out, as they hang without a
// wall to press into.
func climbs(v *view, at *node) []move {
	wall, ok := v.ladder(at.pos)
	if !ok {
		return nil
	}
	x, z := centre(at.pos.X()), centre(at.pos.Z())
	var out []move
	for k := int32(1); k <= maxClimb; k++ {
		top := at.pos.Y() + k
		to := protocol.BlockPos{at.pos.X() + wall[0], top, at.pos.Z() + wall[1]}
		// The body needs the column it rises through, up to the ledge.
		column := v.gather(1, x, z, x, z, floor32(at.y), top+2)
		if !clearIn(column, x, z, at.y, float32(top)+bodyH) {
			break
		}
		if y, ok := v.footing(to); ok {
			across := v.gather(1, x, z, centre(to.X()), centre(to.Z()), floor32(y)-1, floor32(y)+2)
			if _, _, ok := sweepEdge(across, x, z, centre(to.X()), centre(to.Z()), y, stepHeight); ok {
				out = append(out, move{to, y, float64(1 + k)})
			}
		}
		// The next rung is what carries the unit any higher.
		if w, ok := v.ladder(protocol.BlockPos{at.pos.X(), top, at.pos.Z()}); !ok || w != wall {
			break
		}
	}
	return out
}

// descents are the moves off a ledge and down a ladder that backs onto it, to
// the floor at the ladder's foot. The unit walks off and slides, so the way
// back down is one move too.
func descents(v *view, at *node) []move {
	var out []move
	for _, d := range dirs[:4] {
		col := protocol.BlockPos{at.pos.X() + d[0], floor32(at.y+slack) - 1, at.pos.Z() + d[1]}
		back := [2]int32{-d[0], -d[1]}
		if wall, ok := v.ladder(col); !ok || wall != back {
			continue
		}
		x, z := centre(col.X()), centre(col.Z())
		for k := int32(1); k <= maxClimb; k++ {
			foot := protocol.BlockPos{col.X(), col.Y() + 1 - k, col.Z()}
			if wall, ok := v.ladder(foot); !ok || wall != back {
				break
			}
			y, ok := v.footing(foot)
			if !ok {
				continue
			}
			// The body needs the whole column, up to where it stepped off.
			column := v.gather(1, x, z, x, z, foot.Y(), floor32(at.y)+2)
			if clearIn(column, x, z, y, at.y+bodyH) {
				out = append(out, move{foot, y, float64(1 + k)})
			}
			break
		}
	}
	return out
}

// ladder reports whether c holds a ladder, and the step from it to its wall.
func (v *view) ladder(c protocol.BlockPos) ([2]int32, bool) {
	name, known := v.b.Block(c)
	if !known || name != "ladder" {
		return [2]int32{}, false
	}
	var props map[string]any
	if s, ok := v.b.(States); ok {
		_, props, _ = s.State(c)
	}
	dx, dz := shape.LadderWall(props)
	return [2]int32{dx, dz}, true
}
