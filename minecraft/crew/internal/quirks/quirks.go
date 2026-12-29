// Package quirks is the set of blocks that each carry a placement rule of their
// own, one cell or pair per rule. It is test support: the builder stamps it in a
// simulator and, through placecal --conform, on a private server. It is not a
// library blueprint and no unit can be tasked with it.
package quirks

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

const (
	// pitch spaces the cases so that none connects to or supports another.
	pitch = 4
	row   = 6
	// maxPalette is what a blueprint allows, air included.
	maxPalette = 64
)

// Cell is one block the quirks set expects to find afterwards. Support cells
// are only there to be clicked.
type Cell struct {
	Kind    string
	Pos     blueprint.Position
	Block   string
	States  map[string]any
	Support bool
}

// Page is one blueprint of the set and every cell it should leave behind,
// including the upper halves no placement is made for.
type Page struct {
	Blueprint *blueprint.Blueprint
	Cells     []Cell
}

type part struct {
	d      blueprint.Position
	block  string
	states map[string]any
}

type quirk struct {
	kind  string
	parts []part
}

func one(kind, block string, states map[string]any) quirk {
	return quirk{kind, []part{{blueprint.Position{Y: 1}, block, states}}}
}

type m = map[string]any

func cases() []quirk {
	var out []quirk
	add := func(q ...quirk) { out = append(out, q...) }
	for i, upside := range []bool{false, true, false, true} {
		add(one("stairs", "oak_stairs", m{"weirdo_direction": i, "upside_down_bit": upside}))
	}
	for _, half := range []string{"bottom", "top"} {
		add(one("slab", "oak_slab", m{"minecraft:vertical_half": half}))
	}
	add(one("double slab", "oak_double_slab", m{"minecraft:vertical_half": "bottom"}),
		one("double slab", "smooth_stone_double_slab", m{"minecraft:vertical_half": "top"}))
	for _, axis := range []string{"x", "y", "z"} {
		add(one("log", "oak_log", m{"pillar_axis": axis}))
	}
	door := func(block, facing string, open bool) quirk {
		// The game keeps the open state on the lower half only.
		s := func(upper bool) m {
			return m{"minecraft:cardinal_direction": facing, "open_bit": open && !upper, "upper_block_bit": upper}
		}
		return quirk{"door", []part{
			{blueprint.Position{Y: 1}, block, s(false)},
			{blueprint.Position{Y: 2}, block, s(true)},
		}}
	}
	add(door("wooden_door", "south", false), door("iron_door", "west", false), door("wooden_door", "east", true))
	for _, t := range []struct {
		dir          int
		upside, open bool
	}{{0, false, false}, {2, true, false}, {1, false, true}} {
		add(one("trapdoor", "trapdoor", m{"direction": t.dir, "upside_down_bit": t.upside, "open_bit": t.open}))
	}
	for _, g := range []struct {
		facing string
		open   bool
	}{{"south", false}, {"west", false}, {"north", true}} {
		add(one("gate", "fence_gate", m{"minecraft:cardinal_direction": g.facing, "open_bit": g.open}))
	}
	heads := [4]blueprint.Position{{Y: 1, Z: 1}, {X: -1, Y: 1}, {Y: 1, Z: -1}, {X: 1, Y: 1}}
	for _, dir := range []int{0, 3} {
		add(quirk{"bed", []part{
			{blueprint.Position{Y: 1}, "bed", m{"direction": dir, "head_piece_bit": false}},
			{heads[dir], "bed", m{"direction": dir, "head_piece_bit": true}},
		}})
	}
	for _, f := range []int{2, 3, 4, 5} {
		add(one("ladder", "ladder", m{"facing_direction": f}))
	}
	for _, f := range []string{"top", "east", "west", "north", "south"} {
		add(one("torch", "torch", m{"torch_facing_direction": f}))
	}
	for _, l := range []string{"up_north_south", "north", "down_east_west"} {
		add(one("lever", "lever", m{"lever_direction": l, "open_bit": false}))
	}
	add(one("lever", "lever", m{"lever_direction": "east", "open_bit": true}))
	for _, f := range []int{1, 2} {
		add(one("button", "stone_button", m{"facing_direction": f}))
	}
	for delay, facing := range []string{"south", "west", "north", "east"} {
		add(one("repeater", "unpowered_repeater", m{"minecraft:cardinal_direction": facing, "repeater_delay": delay}))
	}
	for _, subtract := range []bool{false, true} {
		add(one("comparator", "unpowered_comparator", m{"minecraft:cardinal_direction": "south", "output_subtract_bit": subtract}))
	}
	add(one("furnace", "furnace", m{"minecraft:cardinal_direction": "east"}),
		one("chest", "chest", m{"minecraft:cardinal_direction": "west"}),
		one("rail", "rail", m{"rail_direction": 0}),
		one("rail", "golden_rail", m{}))
	for _, h := range []int{0, 3} {
		add(one("snow layer", "snow_layer", m{"height": h}))
	}
	for _, n := range []int{0, 2} {
		add(one("candle", "candle", m{"candles": n}))
	}
	for _, n := range []int{0, 3} {
		add(one("sea pickle", "sea_pickle", m{"cluster_count": n}))
	}
	for _, n := range []string{"one_egg", "three_egg"} {
		add(one("turtle egg", "turtle_egg", m{"turtle_egg_count": n}))
	}
	add(one("carpet", "white_carpet", m{}))
	for _, g := range []string{"sand", "gravel"} {
		add(quirk{"gravity", []part{
			{blueprint.Position{Y: 1}, "stone", m{}},
			{blueprint.Position{Y: 2}, g, m{}},
		}})
	}
	for _, tall := range []string{"sunflower", "tall_grass"} {
		add(quirk{"tall plant", []part{
			{blueprint.Position{}, "dirt", m{}},
			{blueprint.Position{Y: 1}, tall, m{"upper_block_bit": false}},
			{blueprint.Position{Y: 2}, tall, m{"upper_block_bit": true}},
		}})
	}
	add(quirk{"water", []part{{blueprint.Position{}, "water", m{}}}})
	add(quirk{"farmland and crop", []part{
		{blueprint.Position{}, "farmland", m{}},
		{blueprint.Position{Y: 1}, "wheat", m{"growth": 0}},
		{blueprint.Position{X: 1}, "water", m{}},
	}})
	return out
}

var sides = map[string]blueprint.Position{
	"top": {Y: 1}, "north": {Z: -1}, "south": {Z: 1}, "west": {X: -1}, "east": {X: 1},
}

// supports is the stone a case needs to be clicked against, taken from the
// recipe for each of its states. A block clicked from underneath needs a column
// to hang its ceiling from.
func supports(q quirk) []blueprint.Position {
	taken := map[blueprint.Position]bool{}
	for _, p := range q.parts {
		taken[p.d] = true
	}
	var out []blueprint.Position
	put := func(p blueprint.Position) {
		if !taken[p] {
			taken[p] = true
			out = append(out, p)
		}
	}
	for _, p := range q.parts {
		// A double slab is made from a single one, which is what gets clicked in.
		block := strings.Replace(p.block, "double_", "", 1)
		r, ok := place.Lookup(block, blueprint.Chosen(block, choose(p.states)))
		d, side := sides[r.Support]
		if !ok || !side || taken[p.d] && r.Support == "bottom" {
			continue
		}
		at := blueprint.Position{X: p.d.X + d.X, Y: p.d.Y + d.Y, Z: p.d.Z + d.Z}
		if r.Support == "top" {
			put(blueprint.Position{X: p.d.X - 1, Y: p.d.Y, Z: p.d.Z})
			put(blueprint.Position{X: p.d.X - 1, Y: p.d.Y + 1, Z: p.d.Z})
		}
		put(at)
	}
	return out
}

// choose drops the states no click is asked for, so that the recipe of a state
// set afterwards is that of the block it starts as.
func choose(states map[string]any) map[string]any {
	out := maps.Clone(states)
	for _, k := range []string{"open_bit", "repeater_delay", "output_subtract_bit", "candles", "cluster_count", "height", "turtle_egg_count"} {
		delete(out, k)
	}
	return out
}

// Pages lays the cases out on as few blueprints as their palettes fit. The
// ground of each is at y 0, which is the floor it is stamped into.
func Pages() ([]Page, error) {
	var pages []Page
	var batch []Cell
	palette := map[string]bool{}
	n := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		page, err := build(fmt.Sprintf("quirks_%d", len(pages)+1), batch)
		if err != nil {
			return err
		}
		pages = append(pages, page)
		batch, palette, n = nil, map[string]bool{}, 0
		return nil
	}
	for _, q := range cases() {
		cells := []Cell{}
		for _, p := range q.parts {
			cells = append(cells, Cell{Kind: q.kind, Pos: p.d, Block: p.block, States: p.states})
		}
		for _, at := range supports(q) {
			cells = append(cells, Cell{Kind: q.kind, Pos: at, Block: "stone", States: m{}, Support: true})
		}
		fresh := map[string]bool{}
		for _, c := range cells {
			if k := key(c.Block, c.States); !palette[k] {
				fresh[k] = true
			}
		}
		if len(palette)+len(fresh) > maxPalette-1 {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		for _, c := range cells {
			palette[key(c.Block, c.States)] = true
			c.Pos.X += 1 + pitch*(n%row)
			c.Pos.Z += 1 + pitch*(n/row)
			batch = append(batch, c)
		}
		n++
	}
	return pages, flush()
}

func key(block string, states map[string]any) string {
	b, _ := json.Marshal(states)
	return block + string(b)
}

func build(name string, cells []Cell) (Page, error) {
	var size blueprint.Size
	at := map[blueprint.Position]Cell{}
	for _, c := range cells {
		size.X, size.Y, size.Z = max(size.X, c.Pos.X+1), max(size.Y, c.Pos.Y+1), max(size.Z, c.Pos.Z+1)
		at[c.Pos] = c
	}
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_"
	bp := &blueprint.Blueprint{Name: name, Kind: "infrastructure", Size: size, Palette: []blueprint.Block{{Name: "air"}}}
	index := map[string]int{}
	for y := range size.Y {
		layer := make([]byte, 0, size.X*size.Z)
		for z := range size.Z {
			for x := range size.X {
				c, ok := at[blueprint.Position{X: x, Y: y, Z: z}]
				if !ok {
					layer = append(layer, alphabet[0])
					continue
				}
				k := key(c.Block, c.States)
				i, seen := index[k]
				if !seen {
					i = len(bp.Palette)
					index[k] = i
					block := blueprint.Block{Name: c.Block}
					if len(c.States) > 0 {
						block.States = maps.Clone(c.States)
					}
					bp.Palette = append(bp.Palette, block)
				}
				layer = append(layer, alphabet[i])
			}
		}
		bp.Layers = append(bp.Layers, string(layer))
	}
	bp.RebuildMaterials()
	if err := bp.Validate(); err != nil {
		return Page{}, fmt.Errorf("%s: %w", name, err)
	}
	slices.SortStableFunc(cells, func(a, b Cell) int { return a.Pos.Y - b.Pos.Y })
	return Page{Blueprint: bp, Cells: cells}, nil
}

// Spell writes a block and its states the way a command takes them.
func Spell(block string, states map[string]any) string {
	if len(states) == 0 {
		return block
	}
	parts := make([]string, 0, len(states))
	for _, k := range slices.Sorted(maps.Keys(states)) {
		v := fmt.Sprint(states[k])
		if s, ok := states[k].(string); ok {
			v = strconv.Quote(s)
		}
		parts = append(parts, strconv.Quote(k)+"="+v)
	}
	return block + " [" + strings.Join(parts, ",") + "]"
}
