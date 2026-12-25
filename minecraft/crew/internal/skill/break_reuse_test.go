package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestBuildEndsABreakBeforeFillingTheCellItCleared(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	w[at] = "dirt"
	r := newRig(t, w, feetAt(3, 1, 5))
	r.creative = true
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	if st, err := r.run(b, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.doomed != 0 || w[at] != "cobblestone" {
		t.Errorf("%d blocks placed into an open break, cell %q", r.doomed, w[at])
	}
}

// A later build may fill the cell a removed scaffold block stood in.
func TestTeardownEndsItsLastBreak(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	at := protocol.BlockPos{6, 1, 6}
	w[at] = "netherrack"
	r := newRig(t, w, feetAt(4, 1, 6))
	if st, err := r.run(NewTeardown(w, r.self, record(t, at)), 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.open != nil {
		t.Errorf("the break at %v is still open", *r.open)
	}
}

// Gravel and sand can fill a cell again on the tick after its break.
func TestABreakStaysDoneWhenItsCellRefills(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	w[at] = "gravel"
	r := newRig(t, w, feetAt(3, 1, 5))
	cb := cellBreak{pos: at, name: "gravel"}
	step := func() bool {
		t.Helper()
		done, err := driveBreak(w, &cb, r, r.Pose())
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	step()
	w[at] = "air"
	if step() {
		t.Fatal("done before the abort had its tick")
	}
	w[at] = "gravel"
	if !step() {
		t.Error("a refilled cell is not reported broken")
	}
}
