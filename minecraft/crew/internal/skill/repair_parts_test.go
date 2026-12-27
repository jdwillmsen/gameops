package skill

import (
	"slices"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	idBed     int32 = 220
	idLantern int32 = 221
)

func init() {
	for name, id := range map[string]int32{"bed": idBed, "lantern": idLantern} {
		itemTable = append(itemTable, protocol.ItemEntry{Name: "minecraft:" + name, RuntimeID: int16(id)})
		creativeIDs[id] = uint32(800 + id)
	}
}

// partsBedRig answers a bed click as the server does: the facing follows the look,
// the head goes in the next cell that way, and a taken head cell places
// nothing.
func partsBedRig(t *testing.T, w simWorld) (*rig, clickWorld) {
	t.Helper()
	r, cw := clickRig(t, w)
	r.alsoPlaces = map[int32]string{idBed: "bed"}
	r.onPlaced = func(_ *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		direction := map[float32]int32{0: 0, 90: 1, 180: 2, 270: 3}[yaw]
		off := [4][3]int32{{0, 0, 1}, {-1, 0, 0}, {0, 0, -1}, {1, 0, 0}}[direction]
		head := protocol.BlockPos{at.X() + off[0], at.Y(), at.Z() + off[2]}
		if w[head] != "air" {
			w[at] = "air"
			return
		}
		w[head] = "bed"
		cw.states[at] = map[string]any{"direction": direction, "head_piece_bit": uint8(0), "occupied_bit": uint8(0)}
		cw.states[head] = map[string]any{"direction": direction, "head_piece_bit": uint8(1), "occupied_bit": uint8(0)}
	}
	return r, cw
}

// The head is west of the foot, so the plan's order comes to it first.
const bedPlan = `fill 5 1 5 5 1 5 bed ["direction"=1,"head_piece_bit"=true,"occupied_bit"=false]
fill 6 1 5 6 1 5 bed ["direction"=1,"head_piece_bit"=false,"occupied_bit"=false]`

func TestRepairPutsABedBackFacingAsPlanned(t *testing.T) {
	t.Parallel()
	for _, debris := range []string{"", "dirt"} {
		w := flatWorld(14)
		if debris != "" {
			w[protocol.BlockPos{5, 1, 5}] = debris
		}
		r, cw := partsBedRig(t, w)
		sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, bedPlan), Area: areaOf(5, 1, 5, 6, 1, 5)})
		if st, err := r.run(sk, 6000); st != Done || err != nil {
			t.Fatalf("%q: %v, %v", debris, st, err)
		}
		text, _ := sk.(Reporter).Report()
		if !strings.HasSuffix(text, "nothing left to repair") || r.placed != 1 {
			t.Errorf("%q: %d placed: %s", debris, r.placed, text)
		}
	}
}

// A second half is made by the click that places the first. Placing from it
// would start another block one cell out.
func TestRepairNeverPlacesFromASecondHalf(t *testing.T) {
	for name, plan := range map[string]string{
		"door": `fill 6 2 5 6 2 5 iron_door ["upper_block_bit"=true,"minecraft:cardinal_direction"="east"]`,
		"bed":  `fill 5 1 5 5 1 5 bed ["direction"=1,"head_piece_bit"=true]`,
		"tall": `fill 6 2 5 6 2 5 tall_grass ["upper_block_bit"=true]`,
	} {
		w := flatWorld(14)
		w[protocol.BlockPos{6, 1, 5}] = "stone"
		r, cw := partsBedRig(t, w)
		sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, plan), Area: areaOf(5, 1, 5, 6, 2, 5)})
		if st, err := r.run(sk, 2000); st != Done || err != nil {
			t.Fatalf("%s: %v, %v", name, st, err)
		}
		if text, _ := sk.(Reporter).Report(); r.placeClicks != 0 {
			t.Errorf("%s: %d clicks: %s", name, r.placeClicks, text)
		}
	}
}

func TestRepairKeepsCorrectStandingSecondHalves(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plan  string
		block string
		state map[string]any
	}{
		{"door", `fill 6 2 5 6 2 5 iron_door ["door_hinge_bit"=false,"upper_block_bit"=true,"minecraft:cardinal_direction"="east"]`, "iron_door", map[string]any{"door_hinge_bit": uint8(1), "upper_block_bit": uint8(1), "minecraft:cardinal_direction": "east"}},
		{"bed", `fill 5 1 5 5 1 5 bed ["direction"=1,"head_piece_bit"=true,"occupied_bit"=false]`, "bed", map[string]any{"direction": int32(1), "head_piece_bit": uint8(1), "occupied_bit": uint8(1)}},
		{"tall plant", `fill 6 2 5 6 2 5 tall_grass ["upper_block_bit"=true]`, "tall_grass", map[string]any{"upper_block_bit": uint8(1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := flatWorld(14)
			at := protocol.BlockPos{6, 2, 5}
			if tc.name == "bed" {
				at = protocol.BlockPos{5, 1, 5}
			}
			w[at] = tc.block
			r, cw := clickRig(t, w)
			cw.states[at] = tc.state
			sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, tc.plan), Area: areaOf(at.X(), at.Y(), at.Z(), at.X(), at.Y(), at.Z())})
			if st, err := r.run(sk, 2000); st != Done || err != nil {
				t.Fatalf("%v, %v", st, err)
			}
			if len(r.cleared) != 0 || r.placeClicks != 0 {
				t.Errorf("cleared %v and clicked %d times", r.cleared, r.placeClicks)
			}
		})
	}
}

func TestRepairClearsWrongBlockFromASecondHalf(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{6, 2, 5}
	w[at] = "stone"
	r, cw := clickRig(t, w)
	sk := NewRepair(cw, r.self, RepairSpec{
		Plan: planOf(t, `fill 6 2 5 6 2 5 iron_door ["upper_block_bit"=true,"minecraft:cardinal_direction"="east"]`),
		Area: areaOf(6, 2, 5, 6, 2, 5),
	})
	if st, err := r.run(sk, 3000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if len(r.cleared) != 1 || r.cleared[0] != at {
		t.Errorf("cleared %v, want %v", r.cleared, at)
	}
}

func TestRepairWaitsForBedSupport(t *testing.T) {
	w := flatWorld(14)
	r, cw := partsBedRig(t, w)
	plan := planOf(t, `fill 6 2 5 6 2 5 bed ["direction"=0,"head_piece_bit"=false]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 2, 5, 6, 2, 5)})
	if st, err := r.run(sk, 2000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); r.placeClicks != 0 || !strings.Contains(text, "unstable 1") {
		t.Errorf("placed unsupported bed with %d clicks: %s", r.placeClicks, text)
	}
}
func TestRepairClearsFromTheTopDown(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	for y := int32(1); y <= 3; y++ {
		w[protocol.BlockPos{6, y, 5}] = "stone"
	}
	r, cw := clickRig(t, w)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, "fill 6 1 5 6 3 5 air"), Area: areaOf(6, 1, 5, 6, 3, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	var levels []int32
	for _, p := range r.cleared {
		levels = append(levels, p.Y())
	}
	if !slices.Equal(levels, []int32{3, 2, 1}) {
		t.Errorf("broke at %v", levels)
	}
}

func TestRepairHangsALanternAfterWhatHoldsIt(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	r.alsoPlaces = map[int32]string{idLantern: "lantern"}
	r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, _ float32) {
		if w[at] == "lantern" {
			cw.states[at] = map[string]any{"hanging": u.BlockFace == 0}
		}
	}
	// The end rod is ordered with the attached blocks, as the lantern is, and
	// is above it.
	r.alsoPlaces[222] = "end_rod"
	plan := planOf(t, "fill 6 2 5 6 2 5 lantern [\"hanging\"=true]\nfill 6 3 5 6 3 5 sea_lantern")
	w[protocol.BlockPos{7, 3, 5}] = "stone"
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 2, 5, 6, 3, 5)})
	if st, err := r.run(sk, 6000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); !strings.HasSuffix(text, "nothing left to repair") {
		t.Errorf("%s", text)
	}
}
