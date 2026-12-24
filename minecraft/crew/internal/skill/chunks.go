package skill

import (
	"errors"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// errChunksNotLoaded is kept apart from noSourceError: a search of ground that
// never arrived says nothing about what is in it.
var errChunksNotLoaded = errors.New("a nearby chunk is not loaded")

// chunkRecheck is how often a waiting search looks again, so it starts on what
// has arrived without reading its whole radius every tick.
const chunkRecheck = 20

// chunkKnower is what a world may offer to say which of it has arrived. One
// that does not is taken as complete.
type chunkKnower interface {
	Loaded(protocol.BlockPos) bool
}

// unloaded reports whether any column the search would read, at the unit's
// height, has yet to arrive.
func (m *Mine) unloaded(p act.Pose) bool {
	world, ok := m.world.(chunkKnower)
	if !ok {
		return false
	}
	feet, r := cellOf(p.Feet), int32(m.radius)
	for cx := (feet.X() - r) >> 4; cx <= (feet.X()+r)>>4; cx++ {
		for cz := (feet.Z() - r) >> 4; cz <= (feet.Z()+r)>>4; cz++ {
			x0, x1, z0, z1 := cx<<4, cx<<4+15, cz<<4, cz<<4+15
			if m.area != nil {
				x0, x1 = max(x0, m.area.Min.X()), min(x1, m.area.Max.X())
				z0, z1 = max(z0, m.area.Min.Z()), min(z1, m.area.Max.Z())
				if x0 > x1 || z0 > z1 {
					continue
				}
			}
			x, z := min(max(feet.X(), x0), x1), min(max(feet.Z(), z0), z1)
			dx, dz := x-feet.X(), z-feet.Z()
			if dx*dx+dz*dz <= r*r && !world.Loaded(protocol.BlockPos{x, feet.Y(), z}) {
				return true
			}
		}
	}
	return false
}

// awaitStep stands still while chunks in reach are missing, looking again now
// and then, and gives up when the wait runs out.
func (m *Mine) awaitStep(a Actuator) outcome {
	p := a.Pose()
	if !m.unloaded(p) {
		m.lookAgain()
		return next
	}
	if m.chunkWait >= chunkWaitTicks {
		return m.failed(a, errChunksNotLoaded)
	}
	if m.chunkWait++; m.chunkWait%chunkRecheck == 0 {
		m.lookAgain()
	}
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

// lookAgain goes back to finding, forgetting the blocks ruled out: no way to
// them could be planned across ground that had not arrived.
func (m *Mine) lookAgain() {
	clear(m.skip)
	m.walkFails, m.phase = 0, mFind
}
