package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// headShaft is pitShaft with the unit's head inside the named block.
func headShaft(t *testing.T, name string) (simWorld, *rig, Skill) {
	t.Helper()
	w, r, s := pitShaft(t, emptyJournal(t))
	w[protocol.BlockPos{20, -1, 20}] = name
	return w, r, s
}

func TestShaftBreaksTheBlockAtItsHeadAndClimbsOut(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cobblestone", "stone", "gravel", "oak_leaves"} {
		w, r, s := headShaft(t, name)

		if st, err := r.run(s, 8000); st != Done || err != nil {
			t.Fatalf("%s: status %v, err %v", name, st, err)
		}
		if len(r.cleared) == 0 || r.cleared[0] != (protocol.BlockPos{20, -1, 20}) {
			t.Errorf("%s: cleared %v first, want the block at the head", name, r.cleared)
		}
		if n := w[protocol.BlockPos{20, -1, 20}]; n == name && name != "cobblestone" {
			t.Errorf("%s still stands at the head", name)
		}
	}
}

func TestShaftBreaksBothBlocksOfATwoBlockLid(t *testing.T) {
	t.Parallel()
	w, r, s := headShaft(t, "cobblestone")
	w[protocol.BlockPos{20, 0, 20}] = "cobblestone"

	if st, err := r.run(s, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	want := []protocol.BlockPos{{20, -1, 20}, {20, 0, 20}}
	if len(r.cleared) < 2 || r.cleared[0] != want[0] || r.cleared[1] != want[1] {
		t.Errorf("cleared %v first, want %v", r.cleared, want)
	}
}

func TestShaftLeavesABlockAtItsHeadThatItMayNotBreak(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(simWorld){
		"a chest":        func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "chest" },
		"planks":         func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "oak_planks" },
		"bedrock":        func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "bedrock" },
		"water beside":   func(w simWorld) { w[protocol.BlockPos{21, -1, 20}] = "water" },
		"lava beside":    func(w simWorld) { w[protocol.BlockPos{20, -1, 21}] = "lava" },
		"gravel on top":  func(w simWorld) { w[protocol.BlockPos{20, 0, 20}] = "gravel" },
		"unknown beside": func(w simWorld) { delete(w, protocol.BlockPos{19, -1, 20}) },
	} {
		w, r, s := headShaft(t, "stone")
		change(w)
		before := w[protocol.BlockPos{20, -1, 20}]

		st, err := r.run(s, 8000)

		if st != Failed || err == nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
		if r.breaks != 0 || w[protocol.BlockPos{20, -1, 20}] != before {
			t.Errorf("%s: %d blocks broken", name, r.breaks)
		}
	}
}
