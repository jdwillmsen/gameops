package path

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// Harmful reports whether a block, given its name without the namespace, hurts
// or traps a unit that stands on it or in it. The planner keeps the body out of
// these and never takes one for a floor.
func Harmful(name string) bool {
	switch name {
	case "lava", "flowing_lava", "fire", "soul_fire", "magma", "cactus", "campfire", "soul_campfire",
		"powder_snow", "sweet_berry_bush", "wither_rose":
		return true
	}
	return false
}

// escapeReach bounds how far through one hazard a plan out of it looks.
const escapeReach = 4

// escape lets a unit already in or on a hazard, with its feet at (x, y, z),
// plan its way off it: that one patch of hazard counts as ordinary ground
// underfoot and as open space around the body. Any other stays barred. It must
// run before the view reads any cell.
func (v *view) escape(x, y, z float32) {
	feet := floor32(y + slack)
	var todo []protocol.BlockPos
	take := func(c protocol.BlockPos) {
		if name, known := v.b.Block(c); !known || !Harmful(name) {
			return
		}
		if _, seen := v.out[c]; seen {
			return
		}
		if v.out == nil {
			v.out = map[protocol.BlockPos]bool{}
		}
		// Below the feet it holds the unit up; level with them it is in the way.
		v.out[c] = c.Y() < feet
		todo = append(todo, c)
	}
	for cx := floor32(x - halfW + slack); cx <= floor32(x+halfW-slack); cx++ {
		for cz := floor32(z - halfW + slack); cz <= floor32(z+halfW-slack); cz++ {
			for cy := floor32(y - slack); cy <= floor32(y+bodyH-slack); cy++ {
				take(protocol.BlockPos{cx, cy, cz})
			}
		}
	}
	near := func(c protocol.BlockPos) bool {
		dx, dz := c.X()-floor32(x), c.Z()-floor32(z)
		return max(dx, -dx) <= escapeReach && max(dz, -dz) <= escapeReach
	}
	for len(todo) > 0 {
		c := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, d := range dirs[:4] {
			if n := (protocol.BlockPos{c.X() + d[0], c.Y(), c.Z() + d[1]}); near(n) {
				take(n)
			}
		}
	}
}
