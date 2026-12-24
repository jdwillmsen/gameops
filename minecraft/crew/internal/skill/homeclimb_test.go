package skill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

var pitHome = protocol.BlockPos{34, 1, 6}

// pit is flat ground with a square hole in it, side cells wide, and the unit
// with cobblestone on its floor.
func pit(t *testing.T, depth, side int32) (simWorld, *rig, *scaffold.Journal) {
	t.Helper()
	w := flatWorld(40)
	w.fill("stone", 0, -depth, 0, 39, 0, 39)
	w.fill("air", 4, 1-depth, 4, 3+side, 0, 3+side)
	r := withPickaxe(newRig(t, w, mgl32.Vec3{4.5, float32(1 - depth), 4.5}))
	r.give(1, idCobblestone, 16)
	return w, r, emptyJournal(t)
}

func goHomeFrom(w simWorld, r *rig, j *scaffold.Journal) (Status, error) {
	return r.run(NewGoHome(w, r.self, pitHome, 2, WithScaffold(j)), 8000)
}

func TestGoHomePillarsOutOfAPitAndTheCleanupDoesNotGoBackIn(t *testing.T) {
	for _, tc := range []struct{ depth, side int32 }{
		{2, 1}, {2, 4}, {3, 1}, {3, 4}, {4, 4}, {6, 4},
	} {
		t.Run(fmt.Sprintf("depth_%d_side_%d", tc.depth, tc.side), func(t *testing.T) {
			w, r, j := pit(t, tc.depth, tc.side)

			if st, err := goHomeFrom(w, r, j); st != Done || err != nil {
				t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
			}
			placed := w.count("cobblestone")
			if placed == 0 || len(j.Standing(0)) != placed {
				t.Fatalf("%d blocks placed, %d recorded", placed, len(j.Standing(0)))
			}

			st, err := r.run(NewTeardown(w, r.self, j), 8000)

			if y := r.Pose().Feet.Y(); y < 0.9 {
				t.Errorf("the cleanup left the unit down at %v", r.Pose().Feet)
			}
			if st != Done || err != nil || len(j.Standing(0)) != 0 {
				t.Errorf("cleanup %v, err %v, %d still recorded", st, err, len(j.Standing(0)))
			}
			// From the rim a two-deep pit's pillar is all within reach.
			if n := w.count("cobblestone"); tc.depth == 2 && n != 0 {
				t.Errorf("%d of %d blocks left in the pit", n, placed)
			}
		})
	}
}

func TestGoHomeSaysWhyItCannotClimbOut(t *testing.T) {
	w, r, j := pit(t, 3, 4)
	r.give(1, idCobblestone, 0)

	st, err := goHomeFrom(w, r, j)

	if st != Failed || err == nil || !strings.Contains(err.Error(), "out of blocks") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestGoHomePlacesNothingWithNoRecordToPutItIn(t *testing.T) {
	w, r, _ := pit(t, 3, 4)

	st, _ := r.run(NewGoHome(w, r.self, pitHome, 2), 8000)

	if st != Failed || w.count("cobblestone") != 0 {
		t.Fatalf("status %v with %d blocks placed", st, w.count("cobblestone"))
	}
}
