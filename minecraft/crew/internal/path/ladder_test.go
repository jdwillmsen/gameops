package path

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// ledge is a wall h high at x >= 4 with a ladder up its face.
func ledge(h int32) stated {
	w := statedFlat()
	for y := int32(1); y <= h; y++ {
		for x := int32(4); x < 8; x++ {
			for z := int32(0); z < 8; z++ {
				w.set(x, y, z, "stone", nil)
			}
		}
		w.set(3, y, 3, "ladder", map[string]any{"facing_direction": int32(4)})
	}
	return w
}

func TestALadderIsClimbedOntoTheLedgeItServes(t *testing.T) {
	for h := int32(2); h <= 4; h++ {
		goal := protocol.BlockPos{6, h + 1, 3}
		plan, err := Find(ledge(h), protocol.BlockPos{0, 1, 3}, goal, 0)
		if err != nil {
			t.Fatalf("ledge %d: %v", h, err)
		}
		if plan[len(plan)-1] != goal {
			t.Errorf("ledge %d: plan %v", h, plan)
		}
	}
}

func TestALedgeWithoutAWholeLadderOrHeadroomIsNotClimbed(t *testing.T) {
	short := ledge(3)
	short.set(3, 2, 3, "air", nil)
	short.set(3, 3, 3, "air", nil)
	capped := ledge(3)
	capped.set(3, 4, 3, "stone", nil)
	for name, w := range map[string]stated{"short": short, "capped": capped} {
		if plan, err := Find(w, protocol.BlockPos{0, 1, 3}, protocol.BlockPos{6, 4, 3}, 0); !errors.Is(err, ErrNoPath) {
			t.Errorf("%s: plan %v, err %v", name, plan, err)
		}
	}
}
