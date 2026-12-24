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

func TestALadderIsAWayDownAsWellAsUp(t *testing.T) {
	// A tower in the middle with the ladder on one face, for each face.
	for facing, out := range map[int32][2]int32{2: {0, -1}, 3: {0, 1}, 4: {-1, 0}, 5: {1, 0}} {
		for _, h := range []int32{2, 8, 31} {
			w := stated{}
			for x := int32(0); x < 9; x++ {
				for z := int32(0); z < 9; z++ {
					w.set(x, 0, z, "stone", nil)
					for y := int32(1); y <= h+3; y++ {
						name := "air"
						if x >= 3 && x <= 5 && z >= 3 && z <= 5 && y <= h {
							name = "stone"
						}
						w.set(x, y, z, name, nil)
					}
				}
			}
			for y := int32(1); y <= h; y++ {
				w.set(4+2*out[0], y, 4+2*out[1], "ladder", map[string]any{"facing_direction": facing})
			}
			top, foot := protocol.BlockPos{4, h + 1, 4}, protocol.BlockPos{4 + 4*out[0], 1, 4 + 4*out[1]}
			if _, err := Find(w, foot, top, 0); err != nil {
				t.Errorf("facing %d up %d: %v", facing, h, err)
			}
			if _, err := Find(w, top, foot, 0); err != nil {
				t.Errorf("facing %d down %d: %v", facing, h, err)
			}
		}
	}
}
