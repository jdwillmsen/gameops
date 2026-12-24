package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A ladder with no states stands against the block on its +z side.
func TestNavigateClimbsALadderOntoALedge(t *testing.T) {
	for h := int32(2); h <= 4; h++ {
		w := flatWorld(12)
		w.fill("dirt", 0, 1, 6, 11, h, 11)
		w.fill("ladder", 3, 1, 5, 3, h, 5)
		r := newRig(t, w, feetAt(3, 1, 1))
		goal := protocol.BlockPos{5, h + 1, 8}
		st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 400)
		if st != Done || err != nil {
			t.Errorf("ledge %d: status %v, err %v, at %v", h, st, err, r.Pose().Feet)
			continue
		}
		near(t, r, goal, 0.8)
	}
}
