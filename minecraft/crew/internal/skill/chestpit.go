package skill

import (
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// outOfPit is called when the walk to a chest has failed for good. A unit shut
// in a pit starts a climb, and a nil error says it has; if it cannot, the
// failure says it is in one.
func (e *pitExit) outOfPit(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, p act.Pose, reason error) error {
	if !e.shutIn(world, p) {
		return reason
	}
	reason = fmt.Errorf("%w: %w", errShutInPit, reason)
	goal, ok := chestSide(world, chest, p)
	if !ok {
		return reason
	}
	return e.start(world, self, goal, reason)
}

// chestSide is the cell by the chest to climb toward: the nearest that opens
// onto wide ground, as one shut behind the chest is no way to it from a rim.
func chestSide(world ChestWorld, chest protocol.BlockPos, p act.Pose) (protocol.BlockPos, bool) {
	cands := standCandidates(world, chest, p)
	if len(cands) == 0 {
		return protocol.BlockPos{}, false
	}
	for _, c := range cands[:min(len(cands), chestProbes)] {
		mid := centre(c)
		if _, far := path.Roam(world, mid.X(), float32(c.Y()), mid.Z(), roamFar); far {
			return c, true
		}
	}
	return cands[0], true
}
