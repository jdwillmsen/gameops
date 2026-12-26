package skill

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair/colosseum"
)

const stairPlan = `fill 6 1 5 6 1 5 oak_stairs ["upside_down_bit"=false,"weirdo_direction"=1]`

func TestRepairPutsAStairBackInItsPlannedStates(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// A planned state is placed by a stamp of one cell, which must not spend the
// run on a refusal.
func TestRepairDoesNotWaitOutARefusedStair(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{6, 1, 5}
	r, cw := clickRig(t, w)
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	plan := planOf(t, `fill 6 1 5 6 1 5 oak_stairs ["upside_down_bit"=false,"weirdo_direction"=1]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 1, 5)})
	st, err := r.run(sk, silentTicks+2*confirmTicks+answerTicks)
	text, _ := sk.(Reporter).Report()
	if st != Done || err != nil || !strings.Contains(text, "1 failed") {
		t.Fatalf("%v, %v, %s, %d clicks", st, err, text, clicks[at])
	}
}

// colosseumSlice is the plan's own blocks in a box, standing as a server would
// hold them: door hinges it chose itself and a corner state on every stair.
func colosseumSlice(t *testing.T, ops []repair.Op, box repair.Box) (simWorld, map[protocol.BlockPos]map[string]any) {
	t.Helper()
	w, states := simWorld{}, map[protocol.BlockPos]map[string]any{}
	for _, op := range repair.ClipOps(ops, box) {
		name, st := repair.Placement(op.Block)
		if strings.HasSuffix(name, "_door") {
			st["door_hinge_bit"] = st["door_hinge_bit"] != true
		}
		if strings.HasSuffix(name, "_stairs") {
			st["minecraft:corner"] = "outer_left"
		}
		for x := op.Box.X0; x <= op.Box.X1; x++ {
			for y := op.Box.Y0; y <= op.Box.Y1; y++ {
				for z := op.Box.Z0; z <= op.Box.Z1; z++ {
					p := protocol.BlockPos{int32(x), int32(y), int32(z)}
					w[p], states[p] = name, st
				}
			}
		}
	}
	return w, states
}

func TestRepairBreaksNothingOnAnUndamagedColosseum(t *testing.T) {
	t.Parallel()
	ops, err := colosseum.Plan()
	if err != nil {
		t.Fatal(err)
	}
	// A pair of double doors and their surroundings, then a flight of stairs.
	for _, a := range []Area{areaOf(-365, 63, -761, -361, 66, -756), areaOf(-303, 49, -855, -298, 51, -851)} {
		box := repair.Box{X0: int(a.Min.X()), Y0: int(a.Min.Y()), Z0: int(a.Min.Z()),
			X1: int(a.Max.X()), Y1: int(a.Max.Y()), Z1: int(a.Max.Z())}
		w, states := colosseumSlice(t, ops, box)
		r := newRig(t, w, feetAt(float32(a.Min.X()), float32(a.Max.Y()+1), float32(a.Min.Z())))
		r.goCreative()
		for run := 1; run <= 2; run++ {
			sk := NewRepair(clickWorld{w, states}, r.self, RepairSpec{Plan: ops, Area: a})
			if st, err := r.run(sk, 2000); st != Done || err != nil {
				t.Fatalf("run %d: %v, %v", run, st, err)
			}
			if r.breaks != 0 || r.placed != 0 {
				text, _ := sk.(Reporter).Report()
				t.Fatalf("run %d broke %d and placed %d: %s", run, r.breaks, r.placed, text)
			}
		}
	}
}

// The server picks a door's hinge, so a plan cannot hold a door to it.
func TestRepairNeverBreaksADoorForItsHinge(t *testing.T) {
	t.Parallel()
	at := protocol.BlockPos{6, 1, 5}
	plan := `fill 6 1 5 6 1 5 iron_door ["door_hinge_bit"=true,"open_bit"=false,"upper_block_bit"=false,"minecraft:cardinal_direction"="east"]`
	for _, standing := range []bool{true, false} {
		w := flatWorld(14)
		r, cw := clickRig(t, w)
		hinged := map[string]any{"door_hinge_bit": false, "upper_block_bit": false, "minecraft:cardinal_direction": "east"}
		if standing {
			w[at], cw.states[at] = "iron_door", hinged
		}
		r.onPlaced = func(_ *protocol.UseItemTransactionData, p protocol.BlockPos, _ float32) { cw.states[p] = hinged }
		sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, plan), Area: areaOf(6, 1, 5, 6, 1, 5)})
		if st, err := r.run(sk, 4000); st != Done || err != nil {
			t.Fatalf("standing %v: %v, %v", standing, st, err)
		}
		if r.breaks != 0 || w[at] != "iron_door" {
			text, _ := sk.(Reporter).Report()
			t.Errorf("standing %v: broke %d, cell %q: %s", standing, r.breaks, w[at], text)
		}
	}
}

func TestOnlyListedBlocksAreBrokenForAState(t *testing.T) {
	for name, want := range map[string]bool{
		"oak_stairs": true, "oak_slab": true, "iron_trapdoor": true, "unpowered_repeater": true, "lantern": true,
		"oak_double_slab": false, "chest": false, "oak_shelf": false, "beehive": false, "bee_nest": false, "bed": false,
		"suspicious_sand": false, "suspicious_gravel": false, "cauldron": false, "wheat": false, "farmland": false,
		"oak_leaves": false, "snow_layer": false, "candle": false, "copper_bulb": false, "iron_door": false,
		"jack_o_lantern": false, "sea_lantern": false, "creaking_heart": false,
	} {
		if got := mayBreak(name, map[string]any{}); got != want {
			t.Errorf("mayBreak(%q) = %v", name, got)
		}
	}
	if mayBreak("creaking_heart", map[string]any{"pillar_axis": "y"}) {
		t.Error("a creaking heart would be broken")
	}
	if !mayBreak("oak_log", map[string]any{"pillar_axis": "x"}) {
		t.Error("a log on the wrong axis is left")
	}
}

// Delay is set by using a repeater, so this one takes the plain click, which
// needs the item's name and not the block's.
func TestRepairPlacesAMissingBlockWhoseItemHasAnotherName(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	plan := planOf(t, `fill 6 1 5 6 1 5 unpowered_repeater ["minecraft:cardinal_direction"="east","repeater_delay"=2]`)
	// The repeater item makes a block of another name.
	r.onPlaced = func(_ *protocol.UseItemTransactionData, p protocol.BlockPos, _ float32) { w[p] = "unpowered_repeater" }
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 1, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); w[at] != "unpowered_repeater" {
		t.Errorf("cell %q: %s", w[at], text)
	}
}

func TestRepairLeavesWaterForTheConsole(t *testing.T) {
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, "fill 6 1 5 8 1 5 water"), Area: areaOf(6, 1, 5, 8, 1, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); r.placeClicks != 0 || !strings.Contains(text, "no item 3") {
		t.Errorf("%d clicks: %s", r.placeClicks, text)
	}
}

func TestRepairMapsOnlyWiringToAnotherItem(t *testing.T) {
	for block, want := range map[string]string{
		"redstone_wire": "redstone", "unpowered_repeater": "repeater", "unpowered_comparator": "comparator",
		"stone_brick_stairs": "stone_brick_stairs", "iron_door": "iron_door",
		"water": "", "reeds": "", "wheat": "", "carrots": "", "standing_sign": "", "wall_banner": "",
		"dead_brain_coral_fan": "", "trip_wire": "", "bamboo_sapling": "",
	} {
		item, can := itemFor(block)
		if !can {
			item = ""
		}
		if item != want {
			t.Errorf("itemFor(%q) = %q, want %q", block, item, want)
		}
	}
}

// The corner is the server's, so a difference in it alone breaks nothing.
func TestRepairLeavesAStairThatDiffersOnlyInItsCorner(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	w := flatWorld(14)
	w[at] = "oak_stairs"
	r, cw := clickRig(t, w)
	cw.states[at] = map[string]any{"weirdo_direction": int32(1), "upside_down_bit": uint8(0), "minecraft:corner": "outer_left"}
	plan := planOf(t, `fill 6 1 5 6 1 5 oak_stairs ["minecraft:corner"="none","upside_down_bit"=false,"weirdo_direction"=1]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 1, 5)})
	if st, err := r.run(sk, 600); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if text, _ := sk.(Reporter).Report(); r.breaks != 0 {
		t.Errorf("broke %d: %s", r.breaks, text)
	}
}

func TestRepairReplacesADoorFacingAsPlanned(t *testing.T) {
	t.Parallel()
	at := protocol.BlockPos{6, 1, 5}
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	// The server takes the facing from the look and picks the hinge itself.
	r.onPlaced = func(_ *protocol.UseItemTransactionData, p protocol.BlockPos, yaw float32) {
		facing := map[float32]string{180: "east", 90: "north", 270: "south", 0: "west"}[yaw]
		cw.states[p] = map[string]any{"door_hinge_bit": uint8(0), "upper_block_bit": uint8(0), "minecraft:cardinal_direction": facing}
	}
	plan := planOf(t, `fill 6 1 5 6 1 5 iron_door ["door_hinge_bit"=true,"open_bit"=false,"upper_block_bit"=false,"minecraft:cardinal_direction"="east"]`)
	sk := NewRepair(cw, r.self, RepairSpec{Plan: plan, Area: areaOf(6, 1, 5, 6, 1, 5)})
	if st, err := r.run(sk, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	text, _ := sk.(Reporter).Report()
	if got := cw.states[at]["minecraft:cardinal_direction"]; got != "east" || r.breaks != 0 || !strings.HasPrefix(text, "repaired 1 cells;") {
		t.Errorf("facing %v, broke %d: %s", got, r.breaks, text)
	}
}
