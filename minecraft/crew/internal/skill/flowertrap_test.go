package skill

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A flower has no collision, so a unit standing in one is not walled in by it.
func TestNavigateOutOfAFlowerTakesNoClimb(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"open_eyeblossom", "closed_eyeblossom", "torchflower", "wildflowers", "golden_dandelion"} {
		w := flatWorld(20)
		w[headChest] = "chest"
		w[protocol.BlockPos{4, 1, 4}] = name
		r := newRig(t, w, feetAt(4, 1, 4))
		r.give(1, idCobblestone, 16)

		st, err := r.run(NewNavigate(w, r.self, protocol.BlockPos{9, 1, 4}, 0.75), 4000)

		if st != Done || err != nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
		if r.jumps != 0 || w[protocol.BlockPos{4, 1, 4}] != name {
			t.Errorf("%s: %d jumps, the cell holds %q", name, r.jumps, w[protocol.BlockPos{4, 1, 4}])
		}
	}
}

// The server places nothing into a flower, so a trapped unit standing in one
// has to pillar from beside it.
func TestShaftTrappedInAFlowerClimbsFromBesideIt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"closed_eyeblossom", "poppy", "oak_sapling"} {
		w, r, s := pitShaft(t, emptyJournal(t))
		w.fill("air", 21, -2, 20, 21, 0, 20)
		flower := protocol.BlockPos{20, -2, 20}
		w[flower] = name

		if st, err := r.run(s, 8000); st != Done || err != nil {
			t.Fatalf("%s: status %v, err %v", name, st, err)
		}
		if w[flower] != name {
			t.Errorf("%s: the cell now holds %q", name, w[flower])
		}
	}
}

func TestShaftTrappedInAFlowerWithNoCellBesideItSaysSo(t *testing.T) {
	t.Parallel()
	w, r, s := pitShaft(t, emptyJournal(t))
	flower := protocol.BlockPos{20, -2, 20}
	w[flower] = "poppy"

	st, err := r.run(s, 8000)

	if st != Failed || err == nil || !strings.Contains(err.Error(), "poppy") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[flower] != "poppy" || r.breaks != 0 || r.jumps != 0 {
		t.Errorf("cell %q, %d breaks, %d jumps", w[flower], r.breaks, r.jumps)
	}
}
