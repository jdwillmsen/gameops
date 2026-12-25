package skill

import (
	"fmt"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

// leftPillar is a recorded column of netherrack with the unit on the ground
// beside it, as a death or a reconnect leaves it.
func leftPillar(t *testing.T, height int32) (*rig, simWorld, *scaffold.Journal) {
	t.Helper()
	r, w, _ := towerBuild(t, 0, 1)
	j := record(t)
	for y := int32(1); y <= height; y++ {
		c := protocol.BlockPos{5, y, 5}
		w[c] = "netherrack"
		if err := j.Add(0, c, "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	return r, w, j
}

func wantNoneLeft(t *testing.T, r *rig, w simWorld, j *scaffold.Journal) {
	t.Helper()
	if st, err := r.run(NewTeardown(w, r.self, j), 12000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := blocksOf(w, "netherrack"); n != 0 || len(j.Standing(0)) != 0 {
		t.Errorf("%d netherrack left, %d recorded", n, len(j.Standing(0)))
	}
}

func TestACreativeUnitTakesDownATallPillarCarryingNothing(t *testing.T) {
	t.Parallel()
	r, w, j := leftPillar(t, 16)
	r.creative = true
	r.tracker.SetUniqueID(1)
	r.send(&packet.UpdatePlayerGameType{GameType: 1, PlayerUniqueID: 1})
	wantNoneLeft(t, r, w, j)
}

func TestCleanupFetchesWhatItNeedsToClimbBack(t *testing.T) {
	t.Parallel()
	for name, height := range map[string]int32{"a tall pillar": 16, "after a death on a low one": 8} {
		t.Run(name, func(t *testing.T) {
			r, w, j := leftPillar(t, height)
			r.chest[0] = slotStack{idNetherrack, 64, 502}
			if err := j.SetSupply(0, chestPos); err != nil {
				t.Fatal(err)
			}
			wantNoneLeft(t, r, w, j)
		})
	}
}

// Every height must come down from the ground, above all those just past what
// a unit standing there can break.
func TestCleanupTakesDownAPillarOfAnyHeight(t *testing.T) {
	t.Parallel()
	for height := int32(1); height <= pillarMax; height++ {
		t.Run(fmt.Sprint(height), func(t *testing.T) {
			r, w, j := leftPillar(t, height)
			r.chest[0] = slotStack{idNetherrack, 64, 502}
			if err := j.SetSupply(0, chestPos); err != nil {
				t.Fatal(err)
			}
			wantNoneLeft(t, r, w, j)
		})
	}
}

// A unit that reconnected partway up still stands on the lower blocks, and
// takes the pillar down from there.
func TestCleanupTakesDownAPillarTheUnitIsPartwayUp(t *testing.T) {
	t.Parallel()
	r, w, _ := towerBuild(t, 0, 1)
	j := record(t)
	for y := int32(1); y <= 12; y++ {
		c := protocol.BlockPos{5, y, 5}
		w[c] = "netherrack"
		if err := j.Add(0, c, "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	// The column above the sixth block is left floating past the unit's head.
	delete(w, protocol.BlockPos{5, 7, 5})
	delete(w, protocol.BlockPos{5, 8, 5})
	w[protocol.BlockPos{5, 7, 5}], w[protocol.BlockPos{5, 8, 5}] = "air", "air"
	r = newRig(t, w, feetAt(5, 7, 5))
	r.chest[0] = slotStack{idNetherrack, 64, 502}
	if err := j.SetSupply(0, chestPos); err != nil {
		t.Fatal(err)
	}
	wantNoneLeft(t, r, w, j)
}

func TestSupplyIsKeptAcrossARestartAndOnlyInItsWorld(t *testing.T) {
	path := t.TempDir() + "/j.json"
	j, err := scaffold.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld("one")
	if err := j.SetSupply(0, [3]int32{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	again, err := scaffold.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	again.SetWorld("one")
	if pos, ok := again.Supply(0); !ok || pos != [3]int32{1, 2, 3} {
		t.Errorf("supply %v %v", pos, ok)
	}
	again.SetWorld("two")
	if _, ok := again.Supply(0); ok {
		t.Error("a chest from another world was offered")
	}
}
