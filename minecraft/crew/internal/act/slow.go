package act

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// How the server slows a unit, each measured from its corrections.
const (
	soulSandWalk = 0.544    // of the walking step's acceleration
	honeyWalk    = 0.421875 // (0.6/0.8)^3: honey is as slick as 0.8
	honeyCarry   = 0.30266  // share of a step that survives into the next
	honeyJump    = 0.6      // of the jump's velocity
	webSlow      = 0.25     // of each horizontal step inside a cobweb
	webSink      = 0.05     // of each vertical step inside a cobweb
)

// footing is what the block under a unit does to its ground movement.
type footing struct{ walk, carry, jump float32 }

func groundUnder(w Solid, feet mgl32.Vec3) footing {
	// Half a block down reaches the block carrying the unit, sunk surfaces
	// like soul sand's included.
	switch nameAt(w, feet[0], feet[1]-0.5, feet[2]) {
	case "soul_sand":
		return footing{soulSandWalk, groundCarry, 1}
	case "honey_block":
		return footing{honeyWalk, honeyCarry, honeyJump}
	}
	return footing{1, groundCarry, 1}
}

// inWeb reports whether any of the unit's body is inside a cobweb.
func inWeb(w Solid, feet mgl32.Vec3) bool {
	for _, x := range [2]float32{feet[0] - halfWidth + skin, feet[0] + halfWidth - skin} {
		for _, z := range [2]float32{feet[2] - halfWidth + skin, feet[2] + halfWidth - skin} {
			for _, y := range [3]float32{feet[1] + skin, feet[1] + 1, feet[1] + bodyHeight - skin} {
				if nameAt(w, x, y, z) == "web" {
					return true
				}
			}
		}
	}
	return false
}

func nameAt(w Solid, x, y, z float32) string {
	b, ok := w.(BlockWorld)
	if !ok {
		return ""
	}
	name, _ := b.Block(protocol.BlockPos{int32(math.Floor(float64(x))), int32(math.Floor(float64(y))), int32(math.Floor(float64(z)))})
	return name
}
