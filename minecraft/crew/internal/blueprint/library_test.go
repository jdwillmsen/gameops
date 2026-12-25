package blueprint_test

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

var rotations = []int{0, 90, 180, 270}

// unbreakable names what no survival player can place, or break once placed.
var unbreakable = set(
	"allow", "barrier", "bedrock", "border_block", "chain_command_block",
	"command_block", "deny", "end_gateway", "end_portal", "end_portal_frame",
	"jigsaw", "mob_spawner", "portal", "reinforced_deepslate",
	"repeating_command_block", "structure_block", "structure_void",
	"trial_spawner", "vault",
)

// unholdable names what a survival world can hold but a survival chest cannot.
var unholdable = set(
	"budding_amethyst", "dirt_path", "farmland", "frosted_ice", "grass_path",
	"suspicious_gravel", "suspicious_sand",
)

// unbuilt lists, by blueprint, the cells a unit leaves out: water is poured,
// soil is tilled, and crops and cane are planted, none of which a block click
// does. A blueprint not listed is one a unit builds whole.
var unbuilt = map[string]map[string]int{
	"auto_crop_farm": {"farmland": 5, "water": 1, "wheat": 5},
	"carrot_field":   {"carrots": 42, "farmland": 42, "water": 7},
	"pumpkin_melon":  {"farmland": 34, "melon_stem": 7, "pumpkin_stem": 7, "water": 7},
	"sugar_cane":     {"reeds": 70, "water": 14},
	"wheat_field":    {"farmland": 42, "water": 7, "wheat": 42},
}

// stranded lists, by blueprint and rotation, the cells a unit takes an item
// for and never finds anything to click: the only click the placement table has
// for that facing is on a cell the circuit leaves empty.
var stranded = map[string]map[int]map[string]int{
	"auto_crop_farm":   {0: {"dispenser": 1}},
	"hidden_staircase": {90: {"quartz_block": 1, "sticky_piston": 1}, 180: {"quartz_block": 2, "sticky_piston": 2}},
	"piston_door":      {180: {"sticky_piston": 4}, 270: {"sticky_piston": 2}},
}

func set(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func obtainable(bp *blueprint.Blueprint) []string {
	var out []string
	for _, p := range bp.Palette {
		name := strings.TrimPrefix(p.Name, "minecraft:")
		if unbreakable[name] || strings.HasPrefix(name, "light_block") || strings.HasPrefix(name, "infested_") {
			out = append(out, fmt.Sprintf("%s cannot be had in survival", p.Name))
		}
	}
	for _, m := range bp.Materials {
		if unholdable[m.Item] || unbreakable[m.Item] {
			out = append(out, fmt.Sprintf("materials asks a chest for %s, which survival cannot give", m.Item))
		}
	}
	return out
}

var sides = map[string]blueprint.Position{
	"bottom": {Y: -1}, "top": {Y: 1},
	"north": {Z: -1}, "south": {Z: 1},
	"west": {X: -1}, "east": {X: 1},
}

func beside(p blueprint.Position, side string) blueprint.Position {
	d := sides[side]
	return blueprint.Position{X: p.X + d.X, Y: p.Y + d.Y, Z: p.Z + d.Z}
}

// restsOnBelow says a block stays only while the one under it does: what the
// validator calls attached, plus flowers and the blocks that fall.
func restsOnBelow(name string) bool {
	switch name {
	case "poppy", "dandelion", "sand", "red_sand", "gravel", "anvil", "scaffolding":
		return true
	}
	return blueprint.NeedsSupport(name) || strings.HasSuffix(name, "concrete_powder")
}

// unitOrder is what a unit places, in the order it places it: the cells a click
// can make, with the doors held back to the end.
func unitOrder(bp *blueprint.Blueprint, rotation int) []blueprint.Cell {
	var cells, doors []blueprint.Cell
	for _, c := range bp.Cells(rotation) {
		switch {
		case !blueprint.Takes(c.Block):
		case strings.HasSuffix(c.Block.Name, "_door"):
			doors = append(doors, c)
		default:
			cells = append(cells, c)
		}
	}
	return append(cells, doors...)
}

// site is what stands on flat ground part way through a build.
type site map[blueprint.Position]string

// solid says a click can land on p: a torch or water is nothing to click.
func (s site) solid(p blueprint.Position) bool {
	if p.Y < 0 {
		return true
	}
	name, ok := s[p]
	return ok && !path.Passable(name)
}

// clickable says a unit clicks p standing: a chest or a door it opens instead.
func (s site) clickable(p blueprint.Position) bool { return s.solid(p) && !act.Interactive(s[p]) }

// target says the unit has something to click to make the cell.
func (s site) target(c blueprint.Cell) bool {
	if !blueprint.ClickDerivable(c.Block.States) {
		r, _ := blueprint.Recipe(c.Block.Name, c.Block.States)
		n := beside(c.Pos, r.Support)
		return s.solid(n) && (r.Soil == "" || s[n] == r.Soil)
	}
	// The unit clicks the block below, else a side, else the one above; a
	// chest or a door only by sneaking, and never from above.
	for side := range sides {
		n := beside(c.Pos, side)
		if s.clickable(n) || side != "top" && s.solid(n) {
			return true
		}
	}
	return false
}

// held says what an attached block lacks to stay as the blueprint asks, or "".
func (s site) held(c blueprint.Cell) string {
	below := beside(c.Pos, "bottom")
	plain := blueprint.ClickDerivable(c.Block.States)
	onFloor := true
	if !plain {
		// A wall torch or a ladder is clicked onto a side, so what is under it
		// does not matter.
		r, _ := blueprint.Recipe(c.Block.Name, c.Block.States)
		onFloor = r.Support == "bottom"
		if !s.solid(beside(c.Pos, r.Support)) {
			return "has nothing to hold it on the " + r.Support
		}
	}
	// A lantern hangs as well as stands.
	hangs := strings.HasSuffix(c.Block.Name, "lantern") && c.Block.Name != "sea_lantern" && s.solid(beside(c.Pos, "top"))
	if onFloor && !hangs && !s.solid(below) {
		return "has nothing under it"
	}
	// A torch clicked onto a side comes out on the wall, not standing.
	if plain && len(c.Block.States) > 0 && !s.clickable(below) {
		for _, side := range []string{"north", "south", "west", "east"} {
			if s.clickable(beside(c.Pos, side)) {
				return "would be clicked onto a wall instead of the floor"
			}
		}
	}
	return ""
}

// supported reports every attached block whose support is not there when its
// turn comes, however the finished structure looks.
func supported(bp *blueprint.Blueprint, rotation int) []string {
	var out []string
	built := site{}
	for _, c := range unitOrder(bp, rotation) {
		if restsOnBelow(c.Block.Name) {
			if why := built.held(c); why != "" {
				out = append(out, fmt.Sprintf("turned %d: %s at %v %s when its turn comes", rotation, c.Block.Name, c.Pos, why))
			}
		}
		built[c.Pos] = c.Block.Name
	}
	return out
}

// unclickable counts, by block name, the cells that have nothing to be clicked
// against in whatever order the unit came back to them. A unit puts such a cell
// back and returns to it, so one merely ordered early is not counted.
func unclickable(bp *blueprint.Blueprint, rotation int) map[string]int {
	cells := unitOrder(bp, rotation)
	built := site{}
	for placed := true; placed; {
		placed = false
		for _, c := range cells {
			if _, done := built[c.Pos]; !done && built.target(c) {
				built[c.Pos], placed = c.Block.Name, true
			}
		}
	}
	out := map[string]int{}
	for _, c := range cells {
		if _, done := built[c.Pos]; !done {
			out[c.Block.Name]++
		}
	}
	return out
}

// skipped counts, by block name, the cells a unit leaves out.
func skipped(bp *blueprint.Blueprint, rotation int) map[string]int {
	out := map[string]int{}
	for _, c := range bp.Cells(rotation) {
		if !blueprint.Takes(c.Block) {
			out[c.Block.Name]++
		}
	}
	return out
}

// halves reports a two-block door that is missing a half. Placing the lower one
// makes both, so a lone upper half is silently never built.
func halves(bp *blueprint.Blueprint) []string {
	var out []string
	at := func(x, y, z int) blueprint.Block {
		if y < 0 || y >= bp.Size.Y {
			return blueprint.Block{}
		}
		return bp.BlockAt(blueprint.Position{X: x, Y: y, Z: z})
	}
	for y := 0; y < bp.Size.Y; y++ {
		for z := 0; z < bp.Size.Z; z++ {
			for x := 0; x < bp.Size.X; x++ {
				b := at(x, y, z)
				if !strings.HasSuffix(b.Name, "_door") || strings.HasSuffix(b.Name, "trapdoor") {
					continue
				}
				other := y + 1
				upper := b.States["upper_block_bit"] == true
				if upper {
					other = y - 1
				}
				o := at(x, other, z)
				if o.Name != b.Name || (o.States["upper_block_bit"] == true) == upper {
					out = append(out, fmt.Sprintf("%s at {%d %d %d} has no other half", b.Name, x, y, z))
				}
			}
		}
	}
	return out
}

// library loads every shipped blueprint. Loading validates, which is what
// holds each materials list to the blocks a unit places.
func library(t *testing.T) map[string]*blueprint.Blueprint {
	t.Helper()
	files, err := fs.Glob(blueprints.Files, "*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no shipped blueprint was read: %v", err)
	}
	out := map[string]*blueprint.Blueprint{}
	for _, f := range files {
		bp, err := blueprint.LoadFS(blueprints.Files, f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[strings.TrimSuffix(f, ".json")] = bp
	}
	return out
}

func TestEveryShippedBlockCanBeHadInSurvival(t *testing.T) {
	for name, bp := range library(t) {
		for _, p := range obtainable(bp) {
			t.Errorf("%s: %s", name, p)
		}
	}
}

func TestEveryShippedAttachedBlockHasItsSupportAtItsTurn(t *testing.T) {
	for name, bp := range library(t) {
		for _, r := range rotations {
			for _, p := range supported(bp, r) {
				t.Errorf("%s: %s", name, p)
			}
		}
	}
}

func TestAUnitSkipsOnlyTheDeclaredCells(t *testing.T) {
	lib := library(t)
	for _, name := range slices.Concat(slices.Collect(maps.Keys(unbuilt)), slices.Collect(maps.Keys(stranded))) {
		if lib[name] == nil {
			t.Errorf("%s is declared but is not shipped", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(lib)) {
		for _, r := range rotations {
			if got := skipped(lib[name], r); !maps.Equal(got, unbuilt[name]) {
				t.Errorf("%s turned %d: a unit skips %v, declared %v", name, r, got, unbuilt[name])
			}
			if got := unclickable(lib[name], r); !maps.Equal(got, stranded[name][r]) {
				t.Errorf("%s turned %d: a unit has nothing to click for %v, declared %v", name, r, got, stranded[name][r])
			}
		}
		for _, p := range halves(lib[name]) {
			t.Errorf("%s: %s", name, p)
		}
	}
}

// Each check must still see the fault it is there for.
func TestLibraryChecksCatchBrokenBlueprints(t *testing.T) {
	wall := map[string]any{"torch_facing_direction": "west"}
	stand := map[string]any{"torch_facing_direction": "top"}
	door := func(upper bool) map[string]any {
		return map[string]any{"minecraft:cardinal_direction": "west", "open_bit": false, "upper_block_bit": upper}
	}
	one := func(palette []blueprint.Block, x, y, z int, layers ...string) *blueprint.Blueprint {
		b := &blueprint.Blueprint{Name: "broken", Kind: "house", Size: blueprint.Size{X: x, Y: y, Z: z}, Palette: palette, Layers: layers}
		b.RebuildMaterials()
		return b
	}
	for _, tc := range []struct {
		name  string
		bp    *blueprint.Blueprint
		check func(*blueprint.Blueprint) []string
		want  string
	}{
		{"bedrock", one([]blueprint.Block{{Name: "bedrock"}}, 1, 1, 1, "0"), obtainable, "cannot be had"},
		{"farmland in a chest", one([]blueprint.Block{{Name: "farmland"}}, 1, 1, 1, "0"), obtainable, "asks a chest for farmland"},
		{"block in mid air", one([]blueprint.Block{{Name: "air"}, {Name: "stone"}}, 1, 2, 1, "0", "1"), counts(unclickable), "map[stone:1]"},
		{"torch over air beside a wall", one([]blueprint.Block{{Name: "air"}, {Name: "stone"}, {Name: "torch", States: stand}}, 2, 2, 1, "10", "12"), at0(supported), "nothing under it"},
		{"wall torch with no wall", one([]blueprint.Block{{Name: "air"}, {Name: "stone"}, {Name: "torch", States: wall}}, 2, 1, 1, "20"), at0(supported), "nothing to hold it"},
		{"door with no floor", one([]blueprint.Block{{Name: "air"}, {Name: "stone"}, {Name: "wooden_door", States: door(false)}, {Name: "wooden_door", States: door(true)}}, 2, 3, 1, "10", "02", "03"), at0(supported), "nothing to hold it"},
		{"torch before its floor", ordered(one([]blueprint.Block{{Name: "stone"}, {Name: "torch", States: stand}}, 1, 2, 1, "0", "1"), blueprint.Position{Y: 1}, blueprint.Position{}), at0(supported), "nothing under it"},
		{"torch on a chest beside a wall", one([]blueprint.Block{{Name: "air"}, {Name: "stone"}, {Name: "torch", States: stand}, {Name: "chest"}}, 2, 2, 1, "31", "21"), at0(supported), "onto a wall"},
		{"lone upper door", one([]blueprint.Block{{Name: "stone"}, {Name: "wooden_door", States: door(true)}}, 1, 2, 1, "0", "1"), halves, "no other half"},
		{"water", one([]blueprint.Block{{Name: "stone"}, {Name: "water"}}, 2, 1, 1, "01"), counts(skipped), "map[water:1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.check(tc.bp)
			if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, tc.want) }) {
				t.Fatalf("got %q, want a problem saying %q", got, tc.want)
			}
		})
	}
}

func counts(f func(*blueprint.Blueprint, int) map[string]int) func(*blueprint.Blueprint) []string {
	return func(b *blueprint.Blueprint) []string { return []string{fmt.Sprint(f(b, 0))} }
}

// ordered gives a blueprint an explicit build order.
func ordered(b *blueprint.Blueprint, order ...blueprint.Position) *blueprint.Blueprint {
	b.BuildOrder = order
	return b
}

func at0(f func(*blueprint.Blueprint, int) []string) func(*blueprint.Blueprint) []string {
	return func(b *blueprint.Blueprint) []string { return f(b, 0) }
}
