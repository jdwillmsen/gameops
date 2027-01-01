package skill

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// hopless is the world in which a plan takes none of the jumps that softStep
// would cancel. A walk planned with one stalls below it until it gives up,
// while one planned over this goes round, or finds no way at once. Only the
// jump is ruled out: the block it would land on can still be walked to from
// its other sides. Such a plan keeps off fences too, and with rails set takes one
// only as the last way there is.
type hopless struct {
	path.Blocks
	rails bool
}

func (h hopless) NoRails() bool { return !h.rails }

func (h hopless) NoJump(from, to protocol.BlockPos) bool {
	return farmlandNear(h.Blocks, from) || farmlandNear(h.Blocks, to)
}

// State keeps the shapes of the world behind it, which a plain Blocks loses.
func (h hopless) State(p protocol.BlockPos) (string, map[string]any, bool) {
	if s, ok := h.Blocks.(path.States); ok {
		return s.State(p)
	}
	name, known := h.Block(p)
	return name, nil, known
}

// BlockHash forwards to the world behind it, for a skill that clicks a chest.
func (h hopless) BlockHash(p protocol.BlockPos) (uint32, bool) {
	if w, ok := h.Blocks.(path.Hasher); ok {
		return w.BlockHash(p)
	}
	return 0, false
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
