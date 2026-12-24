package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestBuildSneaksToPlaceAgainstAChest(t *testing.T) {
	w := flatWorld(14)
	// The cell hangs beside the chest with air below, as a sorter's blocks do.
	beside := protocol.BlockPos{8, 2, 9}
	w[beside] = "chest"
	at := protocol.BlockPos{9, 2, 9}
	w[at] = "air"
	r := newRig(t, w, feetAt(9, 1, 7))
	r.give(0, idCobblestone, 5)
	var clicked protocol.BlockPos
	var sneaked bool
	r.onPlaced = func(u *protocol.UseItemTransactionData, _ protocol.BlockPos, _ float32) {
		clicked, sneaked = u.BlockPosition, r.sneaking
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[at] != "cobblestone" || clicked != beside || !sneaked {
		t.Errorf("block %q, clicked %v sneaking %v", w[at], clicked, sneaked)
	}
}
