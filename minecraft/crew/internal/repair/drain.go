package repair

import (
	"fmt"
	"slices"
)

type cell struct{ x, y, z int }

func isWater(block string) bool {
	name, _ := splitBlock(block)
	return name == "water" || name == "flowing_water"
}

// drain empties each connected flood with one fill. Sources side by side
// refill one another, so removing them row by row never ends. refill puts
// back the planned water that such a fill takes with it.
func (d *Damage) drain() (drain, refill []string) {
	left := map[cell]bool{}
	for _, c := range d.wet {
		left[c] = true
	}
	var boxes []Box
	for _, start := range d.wet {
		if !left[start] {
			continue
		}
		delete(left, start)
		b := Box{X0: start.x, Y0: start.y, Z0: start.z, X1: start.x, Y1: start.y, Z1: start.z}
		for queue := []cell{start}; len(queue) > 0; {
			c := queue[0]
			queue = queue[1:]
			b.X0, b.Y0, b.Z0 = min(b.X0, c.x), min(b.Y0, c.y), min(b.Z0, c.z)
			b.X1, b.Y1, b.Z1 = max(b.X1, c.x), max(b.Y1, c.y), max(b.Z1, c.z)
			for _, n := range []cell{{c.x - 1, c.y, c.z}, {c.x + 1, c.y, c.z}, {c.x, c.y - 1, c.z}, {c.x, c.y + 1, c.z}, {c.x, c.y, c.z - 1}, {c.x, c.y, c.z + 1}} {
				if left[n] {
					delete(left, n)
					queue = append(queue, n)
				}
			}
		}
		boxes = append(boxes, b)
	}
	for _, b := range boxes {
		for _, piece := range split(b) {
			// Only fill takes a replace filter, so one cell is a fill too.
			drain = append(drain, fmt.Sprintf("fill %d %d %d %d %d %d air replace water",
				piece.X0, piece.Y0, piece.Z0, piece.X1, piece.Y1, piece.Z1))
		}
	}
	for _, c := range d.pools {
		if slices.ContainsFunc(boxes, func(b Box) bool { return inBox(b, c.x, c.y, c.z) }) {
			refill = append(refill, fmt.Sprintf("setblock %d %d %d water", c.x, c.y, c.z))
		}
	}
	return drain, refill
}
