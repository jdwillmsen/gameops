package skill

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// A jump tramples where it takes off as much as where it lands, so a plan has
// to rule out both ends: softStep would cancel either.
func TestHoplessRulesOutAJumpAtEitherEnd(t *testing.T) {
	w := newStated(24)
	w.put(10, 1, 10, "farmland", nil)
	h := hopless{Blocks: w}
	beside, away, further := protocol.BlockPos{11, 1, 10}, protocol.BlockPos{12, 2, 10}, protocol.BlockPos{13, 3, 10}
	for name, tc := range map[string]struct {
		from, to protocol.BlockPos
		want     bool
	}{
		"up from beside the bed": {beside, away, true},
		"up to beside the bed":   {away, beside, true},
		"clear of the bed":       {away, further, false},
	} {
		if got := h.NoJump(tc.from, tc.to); got != tc.want {
			t.Errorf("%s: ruled out %v, want %v", name, got, tc.want)
		}
	}
}

// A walled way down beside a bed is no pit where a jump clear of the bed leads
// on from it to open ground. It still is one where that jump only leads to the
// other end of the same small place.
func TestHoplessDropsInWhereAnAllowedJumpLeadsOut(t *testing.T) {
	for name, tc := range map[string]struct {
		beyond int32
		want   error
	}{
		"to open ground": {20, nil},
		"to a dead end":  {2, path.ErrNoPath},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStated(32)
			feet := []int32{3, 2, 2, 2, 2, 1}
			for range tc.beyond {
				feet = append(feet, 3)
			}
			for x := int32(2); x < 32; x++ {
				for z := int32(4); z <= 6; z++ {
					for y := int32(1); y <= 6; y++ {
						w.put(x, y, z, "stone", nil)
					}
				}
			}
			for i, floor := range feet {
				for y := floor; y <= 6; y++ {
					w.put(int32(i)+3, y, 5, "air", nil)
				}
			}
			w.put(2, 2, 5, "farmland", nil)
			if plan, err := path.Find(hopless{Blocks: w}, protocol.BlockPos{3, 3, 5}, protocol.BlockPos{9, 3, 5}, 0); !errors.Is(err, tc.want) {
				t.Errorf("plan %v, err %v, want %v", plan, err, tc.want)
			}
		})
	}
}
