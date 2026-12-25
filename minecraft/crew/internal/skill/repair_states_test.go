package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const stairPlan = `fill 6 1 5 6 1 5 oak_stairs ["upside_down_bit"=false,"weirdo_direction"=1]`

func TestRepairPutsAStairBackInItsPlannedStates(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	for _, standing := range []string{"", "oak_stairs"} {
		w := flatWorld(14)
		r, cw := clickRig(t, w)
		if standing != "" {
			w[at] = standing
			cw.states[at] = map[string]any{"weirdo_direction": int32(3), "upside_down_bit": uint8(0)}
		}
		sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, stairPlan), Area: areaOf(6, 1, 5, 6, 1, 5)})
		if st, err := r.run(sk, 4000); st != Done || err != nil {
			t.Fatalf("%q: %v, %v", standing, st, err)
		}
		if text, _ := sk.(Reporter).Report(); text != "repaired 1 cells; nothing left to repair" {
			t.Errorf("%q: %s, states %v", standing, text, cw.states[at])
		}
	}
}

// Breaking a chest to turn it round would drop what it holds.
func TestRepairLeavesAContainerFacingTheWrongWay(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	w := flatWorld(14)
	w[at] = "chest"
	r, cw := clickRig(t, w)
	cw.states[at] = map[string]any{"minecraft:cardinal_direction": "north"}
	plan := planOf(t, `fill 6 1 5 6 1 5 chest ["minecraft:cardinal_direction"="south"]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 1, 5)})
	if st, err := r.run(sk, 600); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if r.breaks != 0 || w[at] != "chest" {
		t.Errorf("broke %d, cell %q", r.breaks, w[at])
	}
}

// Colosseum stairs hang over air, so only a neighbour can be clicked.
func TestRepairClicksANeighbourWhenNothingIsUnderAStair(t *testing.T) {
	w := flatWorld(14)
	w[protocol.BlockPos{7, 3, 5}] = "stone"
	r, cw := clickRig(t, w)
	var face int32
	placed := r.onPlaced
	r.onPlaced = func(u *protocol.UseItemTransactionData, p protocol.BlockPos, yaw float32) {
		face = u.BlockFace
		placed(u, p, yaw)
	}
	plan := planOf(t, `fill 6 3 5 6 3 5 oak_stairs ["upside_down_bit"=false,"weirdo_direction"=1]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 3, 5, 6, 3, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); text != "repaired 1 cells; nothing left to repair" || face != 4 {
		t.Errorf("%s, clicked face %d", text, face)
	}
}
