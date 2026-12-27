package skill

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

func record(t *testing.T, cells ...protocol.BlockPos) *scaffold.Journal {
	t.Helper()
	j, err := scaffold.Open(filepath.Join(t.TempDir(), "unit.json"))
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld("test")
	for _, c := range cells {
		if err := j.Add(0, [3]int32(c), "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	return j
}

func TestTeardownRemovesOnlyWhatStillStandsAsRecorded(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	var pillar []protocol.BlockPos
	for y := int32(1); y <= 5; y++ {
		p := protocol.BlockPos{6, y, 6}
		w[p] = "netherrack"
		pillar = append(pillar, p)
	}
	// Recorded, but someone else's block stands there now.
	replaced := protocol.BlockPos{8, 1, 6}
	w[replaced] = "stone"
	// Never recorded, though it is the same block.
	others := protocol.BlockPos{4, 1, 6}
	w[others] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 6))
	j := record(t, append(pillar, replaced)...)

	td := NewTeardown(w, r.self, j)
	if st, err := r.run(td, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	for _, p := range pillar {
		if w[p] == "netherrack" {
			t.Errorf("%v is still standing", p)
		}
	}
	if w[replaced] != "stone" || w[others] != "netherrack" {
		t.Errorf("replaced is %q and the unrecorded block %q", w[replaced], w[others])
	}
	if n := len(j.Standing(0)); n != 0 || td.Progress() != 5 {
		t.Errorf("%d still recorded, %d removed", n, td.Progress())
	}
}

func TestTeardownReportsBlocksItCannotReachAndGivesUpInTime(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	high := protocol.BlockPos{6, 30, 6}
	w[high] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 6))
	j := record(t, high)

	for range scaffold.MaxFailures {
		st, err := r.run(NewTeardown(w, r.self, j), 4000)
		if st != Failed || err == nil || !strings.Contains(err.Error(), "1 scaffold blocks could not be removed") {
			t.Fatalf("status %v, err %v", st, err)
		}
		if err := j.Failed(); err != nil {
			t.Fatal(err)
		}
	}
	if !j.GaveUp(0) || j.Due(0, 0, 0) {
		t.Errorf("due %v with %d recorded; want given up but remembered", j.Due(0, 0, 0), len(j.Standing(0)))
	}
}

func TestTeardownWaitsForABlockNotYetShown(t *testing.T) {
	w := flatWorld(14)
	late := protocol.BlockPos{4, 1, 4}
	r := newRig(t, w, feetAt(2, 1, 4))
	j := record(t, late)
	ticks := 0
	r.onTick = func() {
		if ticks++; ticks == 10 {
			w[late] = "netherrack"
		}
	}
	td := NewTeardown(w, r.self, j)
	if st, err := r.run(td, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[late] == "netherrack" || len(j.Standing(0)) != 0 {
		t.Errorf("the late block is %q, %d still recorded", w[late], len(j.Standing(0)))
	}
}

func TestTeardownWalksALongWayBackToItsBlocks(t *testing.T) {
	t.Parallel()
	w := flatWorld(90)
	far := protocol.BlockPos{80, 1, 80}
	w[far] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 2))
	j := record(t, far)
	td := NewTeardown(w, r.self, j)
	if st, err := r.run(td, 6000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[far] == "netherrack" {
		t.Error("the far block is still standing")
	}
}

// The trip to a block over a hole must not count as done short of it, or the
// same trip starts again for ever.
func TestTeardownGivesUpABlockOverAWideHole(t *testing.T) {
	t.Parallel()
	w := flatWorld(90)
	over := protocol.BlockPos{60, 8, 60}
	dig(w, protocol.BlockPos{60, 1, 60}, 7)
	w[over] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 2))
	j := record(t, over)
	st, err := r.run(NewTeardown(w, r.self, j), 6000)
	if st != Failed || err == nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// Grass spreads onto a dirt pillar, which is still the unit's own block. Any
// other name is somebody else's.
func TestTeardownRemovesDirtThatGrewGrass(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	grown, other := protocol.BlockPos{6, 1, 6}, protocol.BlockPos{8, 1, 6}
	// Nowhere to break it from, so it is let go as unreachable dirt would be.
	sunk := protocol.BlockPos{6, -10, 6}
	w[grown], w[other], w[sunk] = "grass_block", "stone", "grass_block"
	r := newRig(t, w, feetAt(2, 1, 6))
	j := record(t)
	for _, c := range []protocol.BlockPos{grown, other, sunk} {
		if err := j.Add(0, [3]int32(c), "dirt"); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := r.run(NewTeardown(w, r.self, j), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if w[grown] == "grass_block" || w[other] != "stone" {
		t.Errorf("grown is %q and the other block %q", w[grown], w[other])
	}
	if n := len(j.Standing(0)); n != 0 {
		t.Errorf("%d still recorded", n)
	}
}
