package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A jump tramples where it takes off as much as where it lands, so a plan has
// to rule out both ends: softStep would cancel either.
func TestHoplessRulesOutAJumpAtEitherEnd(t *testing.T) {
	w := newStated(24)
	w.put(10, 1, 10, "farmland", nil)
	h := hopless{w}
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
