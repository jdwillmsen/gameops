package skill

import (
	"errors"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// A sea lantern is ordered with the attached blocks for its name, so the sand
// planned on it comes up first.
func TestRepairPlacesSandAfterTheBlockItStandsOn(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	plan := planOf(t, "fill 6 1 5 6 1 5 sea_lantern\nfill 6 2 5 6 2 5 sand")
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 2, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); text != "repaired 2 cells; nothing left to repair" {
		t.Errorf("%s", text)
	}
}

// Sand placed over air falls, and the unit's own view never shows it go.
func TestRepairLeavesSandThatWouldFall(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	w[protocol.BlockPos{7, 3, 5}] = "stone"
	r, cw := clickRig(t, w)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, "fill 6 3 5 6 3 5 sand"), Area: areaOf(6, 3, 5, 6, 3, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); r.placeClicks != 0 || !strings.Contains(text, "unstable 1") {
		t.Errorf("%d clicks: %s", r.placeClicks, text)
	}
}

// place_block and a build's plain cells share this one.
func TestPlaceRefusesSandThatWouldFall(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	w[protocol.BlockPos{7, 3, 5}] = "stone"
	r, _ := clickRig(t, w)
	sk := NewPlaceBlock(w, r.self, protocol.BlockPos{6, 3, 5}, "sand")
	st, err := r.run(sk, 4000)
	if st != Failed || !errors.Is(err, act.ErrNoSupport) || r.placeClicks != 0 {
		t.Errorf("%v, %v, %d clicks", st, err, r.placeClicks)
	}
}
