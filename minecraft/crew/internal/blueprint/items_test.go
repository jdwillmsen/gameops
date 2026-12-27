package blueprint

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
)

// serverItems are the item names a Bedrock 1.26.60.6 server accepted from a
// give command, for every item the shipped blueprints need.
var serverItems = strings.Fields(`
	bookshelf carrot cauldron chest cobblestone cobblestone_wall comparator
	composter crafting_table dandelion dirt dispenser farmland fence_gate
	furnace glass glass_pane grass_block hay_block hopper ladder lantern lever melon_block
	melon_seeds oak_fence oak_log oak_planks observer poppy pumpkin
	pumpkin_seeds quartz_block red_concrete redstone redstone_lamp
	redstone_torch repeater sea_lantern smooth_stone spruce_planks sticky_piston
	stone stone_bricks sugar_cane torch water_bucket wheat_seeds white_concrete
	wooden_door wooden_hoe`)

func TestEveryShippedBlockHasAnItemAChestCanHold(t *testing.T) {
	known := map[string]bool{}
	for _, item := range serverItems {
		known[item] = true
	}
	files, err := blueprints.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, err := blueprints.Files.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		var b Blueprint
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		for _, m := range b.Materials {
			if !known[m.Item] {
				t.Errorf("%s: materials lists %q, which is not an item the server has", f.Name(), m.Item)
			}
		}
		for _, p := range b.Palette {
			if p.Name == "air" {
				continue
			}
			seen++
			item := Item(p.Name)
			if !known[item] {
				t.Errorf("%s: %s is placed with %q, which is not an item the server has", f.Name(), p.Name, item)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no shipped blueprint was read")
	}
}

func TestItemComesFromTheCalibrationTable(t *testing.T) {
	for block, want := range map[string]string{
		"potatoes": "potato", "beetroot": "beetroot_seeds", "unpowered_comparator": "comparator",
		"redstone_wire": "redstone", "stone": "stone", "no_such_block": "no_such_block",
	} {
		if got := Item(block); got != want {
			t.Errorf("Item(%q) = %q, want %q", block, got, want)
		}
	}
}

// The list asks for no seed a unit has no click to plant.
func TestOnlyACropAUnitCanPlantIsSupplied(t *testing.T) {
	for _, tc := range []struct {
		block  string
		states map[string]any
		want   bool
	}{
		{"wheat", nil, true},
		{"wheat", map[string]any{"growth": float64(7)}, true},
		{"melon_stem", map[string]any{"growth": float64(7)}, true},
		{"melon_stem", map[string]any{"growth": float64(7), "facing_direction": float64(2)}, false},
		{"pumpkin_stem", map[string]any{"facing_direction": float64(4)}, false},
	} {
		if got := Supplied(Block{Name: tc.block, States: tc.states}); got != tc.want {
			t.Errorf("%s %v: supplied %v, want %v", tc.block, tc.states, got, tc.want)
		}
	}
}
