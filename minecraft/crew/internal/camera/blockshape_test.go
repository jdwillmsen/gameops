package camera

import (
	"strconv"
	"strings"
	"testing"
)

func TestRenderNameCarriesTheShapeStatesChange(t *testing.T) {
	cases := []struct {
		name  string
		props map[string]any
		want  string
	}{
		{"stone_brick_slab", map[string]any{"minecraft:vertical_half": "bottom"}, "stone_brick_slab"},
		{"stone_brick_slab", map[string]any{"minecraft:vertical_half": "top"}, "stone_brick_slab@0,8,0,16,16,16"},
		{"stone_brick_double_slab", map[string]any{"minecraft:vertical_half": "top"}, "stone_brick_double_slab"},
		{"oak_stairs", map[string]any{"weirdo_direction": int32(0), "upside_down_bit": false}, "oak_stairs@0,0,0,16,8,16;8,8,0,16,16,16"},
		{"oak_stairs", map[string]any{"weirdo_direction": int32(1), "upside_down_bit": true}, "oak_stairs@0,8,0,16,16,16;0,0,0,8,8,16"},
		{"snow_layer", map[string]any{"height": int32(3)}, "snow_layer@0,0,0,16,8,16"},
		{"stone", nil, "stone"},
		{"minecraft:standing_sign", map[string]any{"ground_sign_direction": int32(9)}, "minecraft:standing_sign@9"},
		{"minecraft:spruce_wall_sign", map[string]any{"facing_direction": int32(4)}, "minecraft:spruce_wall_sign@4"},
		{"minecraft:oak_hanging_sign", map[string]any{"hanging": true, "attached_bit": false, "facing_direction": int32(2), "ground_sign_direction": int32(0)}, "minecraft:oak_hanging_sign@1,0,2,0"},
		{"minecraft:wall_banner", map[string]any{"facing_direction": int32(5)}, "minecraft:wall_banner@5"},
		{"minecraft:zombie_head", map[string]any{"facing_direction": int32(1)}, "minecraft:zombie_head@1"},
		{"minecraft:piston_head", nil, "minecraft:piston_head"},
		{"minecraft:wheat", map[string]any{"growth": int32(7)}, "minecraft:wheat@7"},
		{"minecraft:nether_wart", map[string]any{"age": int32(2)}, "minecraft:nether_wart@2"},
		{"minecraft:melon_stem", map[string]any{"growth": int32(7), "facing_direction": int32(4)}, "minecraft:melon_stem@7,4"},
		{"minecraft:pumpkin_stem", map[string]any{"growth": int32(2), "facing_direction": int32(0)}, "minecraft:pumpkin_stem@2,0"},
		{"minecraft:torchflower_crop", map[string]any{"growth": int32(5)}, "minecraft:torchflower_crop@5"},
		{"minecraft:pitcher_crop", map[string]any{"growth": int32(3), "upper_block_bit": uint8(1)}, "minecraft:pitcher_crop@3,1"},
		{"minecraft:sweet_berry_bush", map[string]any{"growth": int32(3)}, "minecraft:sweet_berry_bush@3"},
		{"minecraft:cocoa", map[string]any{"age": int32(2), "direction": int32(1)}, "minecraft:cocoa@2,1"},
		{"minecraft:chorus_flower", map[string]any{"age": int32(5)}, "minecraft:chorus_flower@5"},
		{"minecraft:stone_button", map[string]any{"facing_direction": int32(1)}, "minecraft:stone_button@5,0,6,11,2,10"},
		{"minecraft:wooden_button", map[string]any{"facing_direction": int32(2), "button_pressed_bit": uint8(1)}, "minecraft:wooden_button@5,6,15,11,10,16"},
		{"minecraft:lever", map[string]any{"lever_direction": "up_east_west", "open_bit": true}, "minecraft:lever@up_east_west,1"},
		{"minecraft:bell", map[string]any{"attachment": "hanging", "direction": int32(3)}, "minecraft:bell@hanging,3"},
		{"minecraft:grindstone", map[string]any{"attachment": "side", "direction": int32(1)}, "minecraft:grindstone@side,1"},
		{"minecraft:brewing_stand", map[string]any{"brewing_stand_slot_a_bit": true, "brewing_stand_slot_b_bit": false, "brewing_stand_slot_c_bit": true}, "minecraft:brewing_stand@101"},
		{"minecraft:oak_fence", map[string]any{"minecraft:connection_east": false}, "minecraft:oak_fence@6,0,6,10,16,10"},
		{"minecraft:oak_fence", map[string]any{"minecraft:connection_north": true}, "minecraft:oak_fence@6,0,6,10,16,10;7,6,0,9,9,6;7,12,0,9,15,6"},
		{"minecraft:glass_pane", map[string]any{"minecraft:connection_west": true, "minecraft:connection_south": uint8(1)}, "minecraft:glass_pane@7,0,7,9,16,9;7,0,9,9,16,16;0,0,7,7,16,9"},
		{"minecraft:copper_bars", map[string]any{"minecraft:connection_east": true}, "minecraft:copper_bars@7,0,7,9,16,9;9,0,7,16,16,9"},
		{"minecraft:cobblestone_wall", map[string]any{"wall_post_bit": uint8(1), "wall_connection_type_east": "tall", "wall_connection_type_west": "none"}, "minecraft:cobblestone_wall@4,0,4,12,16,12;12,0,5,16,16,11"},
		{"minecraft:cobblestone_wall", map[string]any{"wall_post_bit": uint8(0), "wall_connection_type_north": "short", "wall_connection_type_south": "short"}, "minecraft:cobblestone_wall@5,0,0,11,14,8;5,0,8,11,14,16"},
		{"minecraft:soul_lantern", map[string]any{"hanging": uint8(1)}, "minecraft:soul_lantern@1"},
		{"minecraft:sea_lantern", nil, "minecraft:sea_lantern"},
		{"minecraft:iron_chain", map[string]any{"pillar_axis": "x"}, "minecraft:iron_chain@x"},
		{"minecraft:end_rod", map[string]any{"facing_direction": int32(3)}, "minecraft:end_rod@3"},
		{"minecraft:waxed_copper_lightning_rod", map[string]any{"facing_direction": int32(5)}, "minecraft:waxed_copper_lightning_rod@5"},
		{"minecraft:ladder", map[string]any{"facing_direction": int32(4)}, "minecraft:ladder@4"},
		{"minecraft:rail", map[string]any{"rail_direction": int32(7)}, "minecraft:rail@7"},
		{"minecraft:golden_rail", map[string]any{"rail_direction": int32(1), "rail_data_bit": uint8(1)}, "minecraft:golden_rail@1p"},
		{"minecraft:activator_rail", map[string]any{"rail_direction": int32(2), "rail_data_bit": false}, "minecraft:activator_rail@2"},
		{"minecraft:trapdoor", map[string]any{"open_bit": false, "upside_down_bit": true}, "minecraft:trapdoor@0,13,0,16,16,16"},
		{"minecraft:snow_layer", map[string]any{"height": int32(3)}, "minecraft:snow_layer@0,0,0,16,8,16"},
		{"minecraft:stone_brick_slab", map[string]any{"minecraft:vertical_half": "top"}, "minecraft:stone_brick_slab@0,8,0,16,16,16"},
	}
	for _, c := range cases {
		if got := renderName(c.name, c.props); got != c.want {
			t.Errorf("%s %v = %q, want %q", c.name, c.props, got, c.want)
		}
	}
}

func TestRenderNameCapsTallBoxesAtTheBlock(t *testing.T) {
	got := renderName("oak_trapdoor", map[string]any{"open_bit": false, "upside_down_bit": true})
	if !strings.HasPrefix(got, "oak_trapdoor@0,13,0,16,16,16") {
		t.Errorf("got %q", got)
	}
}

// The substring list this replaces hid every one of these cubes.
func TestWholeCubesAreNotFlaggedNonCube(t *testing.T) {
	for _, n := range []string{"fire_coral_block", "brown_mushroom_block", "red_mushroom_block", "dried_kelp_block",
		"budding_amethyst", "mushroom_stem", "dead_fire_coral_block", "oak_leaves", "flowering_azalea_leaves", "grass_block", "snow",
		"bamboo_planks", "smooth_stone", "design"} {
		if notCube(n) {
			t.Errorf("%s is flagged non-cube", n)
		}
	}
	for _, n := range []string{"oak_button", "wall_sign", "amethyst_cluster", "fire", "rail", "golden_rail", "fire_coral", "oak_stairs",
		"cobblestone_wall", "flower_pot", "pointed_dripstone", "short_grass", "oak_trapdoor"} {
		if !notCube(n) {
			t.Errorf("%s is not flagged non-cube", n)
		}
	}
}

func TestLightBlocksAreNotDrawn(t *testing.T) {
	tab := newMaterialTable()
	for _, n := range []string{"minecraft:light_block_15", "minecraft:light_block", "minecraft:barrier"} {
		if id, _ := tab.id(n); id != 0 {
			t.Errorf("%s got id %d", n, id)
		}
	}
}

func TestShapeVariantsFallBackToTheBlockOncePastTheBudget(t *testing.T) {
	tab := newMaterialTable()
	for i := 0; i < variantBudget; i++ {
		tab.id("minecraft:block_" + strconv.Itoa(i))
	}
	id, _ := tab.id("minecraft:oak_stairs@0,0,0,16,8,16")
	for _, m := range tab.all() {
		if m.ID == id && m.Name != "oak_stairs" {
			t.Errorf("variant past the budget kept its own id: %s", m.Name)
		}
	}
	if base, boxes := splitVariant("oak_stairs@1,2"); base != "oak_stairs" || boxes != "1,2" {
		t.Errorf("split = %q %q", base, boxes)
	}
}

func TestGateFacesItsDirectionAndSwingsOpen(t *testing.T) {
	gate := func(facing string, open, inWall bool) string {
		return renderName("oak_fence_gate", map[string]any{"minecraft:cardinal_direction": facing, "open_bit": open, "in_wall_bit": inWall})
	}
	for name, c := range map[string]struct{ got, post string }{
		"closed south":  {gate("south", false, false), "0,5,7,2,16,9;14,5,7,16,16,9;"},
		"closed east":   {gate("east", false, false), "7,5,0,9,16,2;7,5,14,9,16,16;"},
		"set in a wall": {gate("south", false, true), "0,2,7,2,13,9;"},
		"open south":    {gate("south", true, false), ";0,6,13,2,15,15;"},
		"open north":    {gate("north", true, false), ";0,6,1,2,15,3;"},
		"open west":     {gate("west", true, false), ";1,6,0,3,15,2;"},
	} {
		if !strings.Contains(c.got, c.post) {
			t.Errorf("%s = %q, want it to hold %q", name, c.got, c.post)
		}
	}
}

func TestButtonSitsOnTheFaceItSticksOutFrom(t *testing.T) {
	for facing, want := range []string{
		"5,14,6,11,16,10", "5,0,6,11,2,10", "5,6,14,11,10,16", "5,6,0,11,10,2", "14,6,5,16,10,11", "0,6,5,2,10,11",
	} {
		got := renderName("stone_button", map[string]any{"facing_direction": int32(facing)})
		if got != "stone_button@"+want {
			t.Errorf("facing %d = %q, want %q", facing, got, want)
		}
	}
}

func TestRenderNameCarriesModelState(t *testing.T) {
	for name, tc := range map[string]struct {
		block string
		props map[string]any
		want  string
	}{
		"bed":       {"minecraft:bed", map[string]any{"direction": int32(2), "head_piece_bit": uint8(1)}, "minecraft:bed@2,1"},
		"chest":     {"minecraft:chest", map[string]any{"minecraft:cardinal_direction": "west"}, "minecraft:chest@west"},
		"campfire":  {"minecraft:campfire", map[string]any{"minecraft:cardinal_direction": "east", "extinguished": uint8(1)}, "minecraft:campfire@east,0"},
		"candle":    {"minecraft:red_candle", map[string]any{"candles": int32(3), "lit": uint8(1)}, "minecraft:red_candle@3,1"},
		"cake":      {"minecraft:candle_cake", map[string]any{"lit": uint8(1)}, "minecraft:candle_cake"},
		"amethyst":  {"minecraft:amethyst_cluster", map[string]any{"minecraft:block_face": "down"}, "minecraft:amethyst_cluster@down"},
		"dripstone": {"minecraft:pointed_dripstone", map[string]any{"dripstone_thickness": "frustum", "hanging": uint8(1)}, "minecraft:pointed_dripstone@frustum,1"},
		"dripleaf":  {"minecraft:big_dripleaf", map[string]any{"big_dripleaf_head": uint8(1)}, "minecraft:big_dripleaf@1"},
	} {
		if got := renderName(tc.block, tc.props); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
