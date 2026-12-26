package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestBuildCountsABlockShownWhileItWaitsOnce(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{6, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(at)})
	r.onTick = func() {
		if b.stage == bsWait {
			w[at] = "oak_planks"
		}
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 1 || rep.AlreadyCorrect != 0 || clicks[at] != 2 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}

// The walk back to a cell put off is long enough for its block to turn up.
func TestBuildTakesABlockShownOnTheWayBackToItsCell(t *testing.T) {
	t.Parallel()
	w := flatWorld(24)
	r := creativeRig(t, w, 1, 1, 5)
	at, far := protocol.BlockPos{3, 1, 5}, protocol.BlockPos{20, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(at, protocol.BlockPos{19, 1, 5}, far)})
	r.onTick = func() {
		if b.stage == bsPlace && b.cur == 0 && w[far] == "oak_planks" && r.Actuator.Pose().Feet.X() < 12 {
			w[at] = "oak_planks"
		}
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 3 || rep.AlreadyCorrect != 0 || clicks[at] != 2 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}

// Repair answers for one cell at a time and goes on past a refused one, so the
// stamp it makes does not wait.
func TestBuildAskedToFailAtOnceDoes(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{6, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(at)})
	b.atOnce = true
	st, err := r.run(b, 4000)
	if st != Failed || err == nil || err.Error() != "placing oak_planks: the server did not confirm the placed block" || clicks[at] != 2 {
		t.Fatalf("status %v, err %v, %d clicks", st, err, clicks[at])
	}
}

func TestBuildDoesNotClickForARecipeBlockThatTurnedUp(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	at := protocol.BlockPos{8, 1, 8}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	cell := stairsAt(at)
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{cell}})
	r.onTick = func() {
		if b.stage == bsPlace && b.refused[0] > 0 && !b.click.clicked && b.click.looked == 2 {
			w[at], cw.states[at] = cell.Block, cell.States
		}
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 1 || rep.AlreadyCorrect != 0 || clicks[at] != 1 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}

// Whatever is found in a cell the unit comes back to is cleared, as on a first
// visit.
func TestBuildClearsAnotherBlockThatTurnedUpWhileItWaited(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{6, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: 2})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(at)})
	shown := false
	r.onTick = func() {
		if b.stage == bsWait && !shown {
			w[at], shown = "stone", true
		}
	}
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 1 || rep.Cleared != 1 || w[at] != "oak_planks" || clicks[at] != 3 {
		t.Errorf("report %+v, %s in the cell, %d clicks", rep, w[at], clicks[at])
	}
}
