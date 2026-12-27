package skill

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// hopless is the world with water for each block that softStep would keep the
// unit from jumping onto: a raised bed, or a chest or a composter beside one.
// A plan over one stalls below it until the walk gives up, while a plan in this
// world goes round it, or finds no way at once.
type hopless struct {
	path.Blocks
	// feet is where the unit is. The block under it stays a floor, since a walk
	// may start on one that it could not get back onto.
	feet func() mgl32.Vec3
}

func (h hopless) Block(p protocol.BlockPos) (string, bool) {
	name, known := h.Blocks.Block(p)
	if known && h.outOfReach(p) {
		return "water", true
	}
	return name, known
}

// State keeps the shapes of the world behind it, which a plain Blocks loses.
func (h hopless) State(p protocol.BlockPos) (string, map[string]any, bool) {
	name, known := h.Block(p)
	if s, ok := h.Blocks.(path.States); ok {
		if was, props, known := s.State(p); was == name {
			return name, props, known
		}
	}
	return name, nil, known
}

// BlockHash forwards to the world behind it, for a skill that clicks a chest.
func (h hopless) BlockHash(p protocol.BlockPos) (uint32, bool) {
	if w, ok := h.Blocks.(path.Hasher); ok {
		return w.BlockHash(p)
	}
	return 0, false
}

// outOfReach says that p has a side with farmland by it that a unit could get
// up from only by a jump.
func (h hopless) outOfReach(p protocol.BlockPos) bool {
	top := h.top(p)
	if top == 0 || h.under(p, top) {
		return false
	}
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			n := protocol.BlockPos{p.X() + dx, p.Y(), p.Z() + dz}
			// The cheap look first: most ground has a full block on every side.
			if n == p || h.top(n) >= 1 || !farmlandNear(h.Blocks, n) {
				continue
			}
			from, ok := path.Footing(h.Blocks, n)
			if rise := float32(p.Y()) + top - from; ok && rise > stepUp && path.CanJumpBack(rise) {
				return true
			}
		}
	}
	return false
}

// top is how high the block at p reaches above the bottom of its cell.
func (h hopless) top(p protocol.BlockPos) float32 {
	var top float32
	for _, b := range path.NewSolid(h.Blocks).Shape(p) {
		top = max(top, b.Max[1])
	}
	return top
}

// under says the unit stands on p.
func (h hopless) under(p protocol.BlockPos, top float32) bool {
	feet, c := h.feet(), centre(p)
	return math.Abs(float64(feet.Y()-float32(p.Y())-top)) < levelSlack &&
		math.Abs(float64(feet.X()-c.X())) < 0.8 && math.Abs(float64(feet.Z()-c.Z())) < 0.8
}

// farmlandNear reports whether a jump with the feet in this cell could come
// down on farmland.
func farmlandNear(world path.Blocks, feet protocol.BlockPos) bool {
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-2); dy <= 0; dy++ {
			for dz := int32(-1); dz <= 1; dz++ {
				if name, known := world.Block(protocol.BlockPos{feet.X() + dx, feet.Y() + dy, feet.Z() + dz}); known && name == "farmland" {
					return true
				}
			}
		}
	}
	return false
}
