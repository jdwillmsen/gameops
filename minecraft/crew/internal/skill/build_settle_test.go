package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A unit that has just stepped out of a cell is still moving, and the server
// may not yet have it clear: a click sent then is turned down.
func TestBuildWaitsToStandStillBeforeFillingTheCellItLeft(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	r := newRig(t, w, feetAt(5, 1, 5))
	r.creative, r.lags, r.avoid = true, true, at
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	if st, err := r.run(b, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.refused != 0 || w[at] != "cobblestone" {
		t.Errorf("%d clicks refused, cell %q", r.refused, w[at])
	}
}
