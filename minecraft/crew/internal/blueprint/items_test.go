package blueprint

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// serverItems are the item names a Bedrock 1.26.60.6 server accepted from a
// give command, for every item the shipped blueprints need.
var serverItems = strings.Fields(`
	bookshelf carrot cauldron chest cobblestone cobblestone_wall comparator
	composter crafting_table dandelion dirt dispenser farmland fence_gate
	furnace glass grass_block hay_block hopper ladder lantern lever melon_block
	melon_seeds oak_fence oak_log oak_planks observer poppy pumpkin
	pumpkin_seeds quartz_block red_concrete redstone redstone_lamp
	redstone_torch repeater sea_lantern smooth_stone spruce_planks sticky_piston
	stone stone_bricks torch wheat_seeds white_concrete wooden_door`)

// noItem are blocks no held item places in one click on a dry site: water
// comes from a bucket, and sugar cane stands only beside water.
var noItem = map[string]bool{"water": true, "reeds": true}

func TestEveryShippedBlockHasAnItemAChestCanHold(t *testing.T) {
	known := map[string]bool{}
	for _, item := range serverItems {
		known[item] = true
	}
	table, err := place.Default()
	if err != nil {
		t.Fatal(err)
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
		for _, p := range b.Palette {
			if p.Name == "air" || noItem[p.Name] {
				continue
			}
			seen++
			item := Item(p.Name)
			if !known[item] {
				t.Errorf("%s: %s is placed with %q, which is not an item the server has", f.Name(), p.Name, item)
			}
			if block, ok := table.Blocks[p.Name]; ok && block.Item != "" && block.Item != "minecraft:"+item {
				t.Errorf("%s: %s is placed with %q, but calibration placed it with %q", f.Name(), p.Name, item, block.Item)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no shipped blueprint was read")
	}
}
