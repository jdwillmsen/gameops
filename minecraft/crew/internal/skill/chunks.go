package skill

import (
	"errors"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// chunksMissing is added to a search's failure when ground it should have read
// never arrived, which says nothing about what is in it.
const chunksMissing = ": a nearby chunk is not loaded"

// chunkRecheck is how often a waiting search looks again, so it starts on what
// has arrived without reading its whole radius every tick.
const chunkRecheck = 20

// chunkKnower is what a world may offer to say which of it has arrived. One
// that does not is taken as complete.
type chunkKnower interface {
	Loaded(protocol.BlockPos) bool
}

// floorY is the lowest block of the Overworld.
const floorY = -64

// arrived reports whether the ground at pos has been received. It looks a
// sub-chunk lower as well, because the air above a column counts as received
// before the ground under it does.
func arrived(world path.Blocks, pos protocol.BlockPos) bool {
	w, ok := world.(chunkKnower)
	if !ok {
		return true
	}
	below := protocol.BlockPos{pos.X(), max(pos.Y()-16, floorY), pos.Z()}
	return w.Loaded(pos) && w.Loaded(below)
}

// unloadedAround reports whether any column within r of feet, and inside area
// when there is one, has yet to arrive.
func unloadedAround(world path.Blocks, feet protocol.BlockPos, r int32, area *Area) bool {
	if _, ok := world.(chunkKnower); !ok {
		return false
	}
	for cx := (feet.X() - r) >> 4; cx <= (feet.X()+r)>>4; cx++ {
		for cz := (feet.Z() - r) >> 4; cz <= (feet.Z()+r)>>4; cz++ {
			x0, x1, z0, z1 := cx<<4, cx<<4+15, cz<<4, cz<<4+15
			if area != nil {
				x0, x1 = max(x0, area.Min.X()), min(x1, area.Max.X())
				z0, z1 = max(z0, area.Min.Z()), min(z1, area.Max.Z())
				if x0 > x1 || z0 > z1 {
					continue
				}
			}
			x, z := min(max(feet.X(), x0), x1), min(max(feet.Z(), z0), z1)
			dx, dz := x-feet.X(), z-feet.Z()
			if dx*dx+dz*dz <= r*r && !arrived(world, protocol.BlockPos{x, feet.Y(), z}) {
				return true
			}
		}
	}
	return false
}

func (m *Mine) unloaded(p act.Pose) bool {
	return unloadedAround(m.world, cellOf(p.Feet), int32(m.radius), m.area)
}

// awaitStep stands still while chunks in reach are missing, looking again now
// and then and once more when the wait runs out.
func (m *Mine) awaitStep(a Actuator) outcome {
	p := a.Pose()
	if m.chunkWait >= chunkWaitTicks || !m.unloaded(p) {
		m.lookAgain()
		return next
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

// awaitGround spends one tick of the wait for ground round the unit, and says
// whether it did. An explore must not rule out ground it has not seen.
func (e *Explore) awaitGround(a Actuator) (outcome, bool) {
	if e.chunkWait >= chunkWaitTicks || !unloadedAround(e.world, cellOf(a.Pose().Feet), defaultRadius, nil) {
		return outcome{}, false
	}
	e.chunkWait++
	return e.idle(a), true
}

// gaveUp is the failure of an explore, saying so when ground was still missing.
func (e *Explore) gaveUp(a Actuator, msg string) outcome {
	if unloadedAround(e.world, cellOf(a.Pose().Feet), defaultRadius, nil) {
		msg += chunksMissing
	}
	return outcome{st: Failed, err: errors.New(msg)}
}
