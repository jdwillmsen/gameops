package blueprint

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
)

type Block struct {
	Name   string         `json:"name"`
	States map[string]any `json:"states,omitempty"`
}

type Size struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}
type Position struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}
type Material struct {
	Item  string `json:"item"`
	Count int    `json:"count"`
}

// Stack is a stack put into a container before a check, for circuits that
// move items.
type Stack struct {
	At    Position `json:"at"`
	Item  string   `json:"item"`
	Count int      `json:"count"`
	Slot  int      `json:"slot,omitempty"`
}

type Check struct {
	Items    []Stack  `json:"items,omitempty"`
	Set      Position `json:"set"`
	Block    Block    `json:"block"`
	Expect   Position `json:"expect"`
	Expected Block    `json:"expected"`
}

type Blueprint struct {
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Size       Size       `json:"size"`
	Palette    []Block    `json:"palette"`
	Layers     []string   `json:"layers"`
	BuildOrder []Position `json:"build_order,omitempty"`
	Materials  []Material `json:"materials"`
	// Stock is put into containers after the blocks: a circuit's own
	// supplies, which block placement alone cannot give it.
	Stock  []Stack `json:"stock,omitempty"`
	Checks []Check `json:"checks,omitempty"`
}

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_"

func indexAt(layer string, i int) int { return strings.IndexByte(alphabet, layer[i]) }

func Load(path string) (*Blueprint, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// LoadFS reads a named blueprint from an embedded filesystem, so stamping
// works in a binary built without a checkout.
func LoadFS(fsys fs.FS, name string) (*Blueprint, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func Parse(data []byte) (*Blueprint, error) {
	var bp Blueprint
	if err := json.Unmarshal(data, &bp); err != nil {
		return nil, err
	}
	// encoding/json decodes numbers as float64, but rotation and command
	// emission below must see integral states as ints.
	for i := range bp.Palette {
		normalizeStates(bp.Palette[i].States)
	}
	for i := range bp.Checks {
		normalizeStates(bp.Checks[i].Block.States)
		normalizeStates(bp.Checks[i].Expected.States)
	}
	if err := bp.Validate(); err != nil {
		return nil, err
	}
	return &bp, nil
}

// normalizeStates turns the JSON float64 encoding of an integral state back
// into an int; fractional values are left alone for Validate to reject later.
func normalizeStates(states map[string]any) {
	for k, v := range states {
		if f, ok := v.(float64); ok && f == math.Trunc(f) {
			states[k] = int(f)
		}
	}
}

func (b *Blueprint) Warnings() []string {
	var warns []string
	for _, block := range b.Palette {
		clean := strings.TrimPrefix(block.Name, "minecraft:")
		if strings.Contains(clean, "repeater") {
			warns = append(warns, fmt.Sprintf("palette entry %q: repeaters placed by console commands stay unpowered on BDS 1.26", block.Name))
			break
		}
	}
	return warns
}

func (b *Blueprint) Validate() error {
	if b.Name == "" {
		return fmt.Errorf("name is required")
	}
	if b.Kind != "house" && b.Kind != "redstone" && b.Kind != "farm" && b.Kind != "infrastructure" {
		return fmt.Errorf("invalid kind %q", b.Kind)
	}
	if b.Size.X < 1 || b.Size.Y < 1 || b.Size.Z < 1 || b.Size.X > 48 || b.Size.Y > 48 || b.Size.Z > 48 {
		return fmt.Errorf("size axes must be 1..48")
	}
	if len(b.Layers) != b.Size.Y {
		return fmt.Errorf("got %d layers, want %d", len(b.Layers), b.Size.Y)
	}
	if len(b.Palette) == 0 || len(b.Palette) > len(alphabet) {
		return fmt.Errorf("palette must contain 1..64 blocks")
	}
	for i, block := range b.Palette {
		if block.Name == "" {
			return fmt.Errorf("palette entry %d has no block name", i)
		}
	}
	counts := map[string]int{}
	blocks := 0
	for y, layer := range b.Layers {
		if len(layer) != b.Size.X*b.Size.Z {
			return fmt.Errorf("layer %d has %d cells, want %d", y, len(layer), b.Size.X*b.Size.Z)
		}
		for i := range layer {
			p := indexAt(layer, i)
			if p < 0 || p >= len(b.Palette) {
				return fmt.Errorf("palette index %q out of range at layer %d", layer[i], y)
			}
			block := b.Palette[p]
			if block.Name != "air" {
				blocks++
				if listed(block) {
					counts[block.Name]++
				}
			}
		}
	}
	if blocks == 0 {
		return fmt.Errorf("blueprint contains only air")
	}
	want := materials(counts)
	if len(want) != len(b.Materials) {
		return fmt.Errorf("materials do not match blocks")
	}
	for i := range want {
		if want[i] != b.Materials[i] {
			return fmt.Errorf("materials do not match blocks")
		}
	}
	order := make(map[Position]int, b.Size.X*b.Size.Y*b.Size.Z)
	if len(b.BuildOrder) > 0 {
		// An explicit build_order is an override, so every property of it
		// is checked here rather than trusted.
		lastY := -1
		for i, p := range b.BuildOrder {
			if p.X < 0 || p.X >= b.Size.X || p.Y < 0 || p.Y >= b.Size.Y || p.Z < 0 || p.Z >= b.Size.Z {
				return fmt.Errorf("build_order position %v is outside size", p)
			}
			if p.Y < lastY {
				return fmt.Errorf("build_order must place bottom-up layers")
			}
			lastY = p.Y
			order[p] = i
		}
		if len(order) != b.Size.X*b.Size.Y*b.Size.Z {
			return fmt.Errorf("build_order must contain every cell exactly once")
		}
	} else {
		for i, p := range b.PlacementOrder() {
			order[p] = i
		}
	}
	for y, layer := range b.Layers {
		for z := 0; z < b.Size.Z; z++ {
			for x := 0; x < b.Size.X; x++ {
				idx := indexAt(layer, z*b.Size.X+x)
				name := b.Palette[idx].Name
				pos := Position{x, y, z}
				if needsSupport(name) {
					support := Position{x, y - 1, z}
					if y == 0 || order[support] >= order[pos] {
						return fmt.Errorf("%s at %v is ordered before its support", name, pos)
					}
				}
			}
		}
	}
	if err := b.validateStacks(b.Stock); err != nil {
		return err
	}
	if len(b.Checks) > 0 && b.Kind != "redstone" {
		return fmt.Errorf("checks are only valid for redstone blueprints")
	}
	for _, c := range b.Checks {
		for _, p := range []Position{c.Set, c.Expect} {
			if p.X < 0 || p.X >= b.Size.X || p.Y < 0 || p.Y >= b.Size.Y || p.Z < 0 || p.Z >= b.Size.Z {
				return fmt.Errorf("check position %v is outside size", p)
			}
		}
		if err := b.validateStacks(c.Items); err != nil {
			return err
		}
		if c.Block.Name == "" || c.Expected.Name == "" {
			return fmt.Errorf("checks require set and expected block names")
		}
	}
	return nil
}

func (b *Blueprint) validateStacks(stacks []Stack) error {
	for _, l := range stacks {
		if l.At.X < 0 || l.At.X >= b.Size.X || l.At.Y < 0 || l.At.Y >= b.Size.Y || l.At.Z < 0 || l.At.Z >= b.Size.Z {
			return fmt.Errorf("stack position %v is outside size", l.At)
		}
		if l.Item == "" || l.Count < 1 || l.Count > 64 || l.Slot < 0 {
			return fmt.Errorf("stacks require a name, a count of 1..64 and a slot")
		}
	}
	return nil
}

// plants are what stands only while something is under it, and is not named
// like any of the other attached blocks. Full blocks that share a word with
// one, such as a mushroom block or a bamboo block, are left out, and so is
// mangrove_propagule: a hanging one has its support above it.
var plants = map[string]bool{
	"allium": true, "azure_bluet": true, "bamboo": true, "blue_orchid": true,
	"brown_mushroom": true, "cactus": true, "cactus_flower": true,
	"closed_eyeblossom": true, "cornflower": true, "crimson_fungus": true,
	"dandelion": true, "flower_pot": true, "golden_dandelion": true, "lilac": true,
	"lily_of_the_valley": true, "open_eyeblossom": true,
	"oxeye_daisy": true, "peony": true, "pink_petals": true, "pitcher_plant": true,
	"poppy": true, "red_mushroom": true, "rose_bush": true, "snow_layer": true,
	"sunflower": true, "warped_fungus": true, "wildflowers": true, "wither_rose": true,
}

// needsSupport reports whether a block can only exist attached to, sitting
// on or hanging from another block: both the derived placement order and
// the support check must place these after their support. sea_lantern is
// a solid block despite the name, so lanterns match exactly.
func needsSupport(name string) bool {
	clean := strings.TrimPrefix(name, "minecraft:")
	if clean == "redstone_lamp" || clean == "lit_redstone_lamp" || clean == "redstone_block" {
		return false
	}
	if clean == "lantern" || clean == "soul_lantern" || clean == "ladder" || clean == "redstone_wire" ||
		plants[clean] || strings.HasSuffix(clean, "_sapling") || strings.HasSuffix(clean, "_tulip") {
		return true
	}
	return strings.Contains(clean, "torch") || strings.Contains(clean, "door") ||
		strings.Contains(clean, "rail") || strings.Contains(clean, "repeater") ||
		strings.Contains(clean, "comparator") || strings.Contains(clean, "button") ||
		strings.Contains(clean, "lever") || strings.Contains(clean, "carpet") ||
		strings.Contains(clean, "sign") || strings.Contains(clean, "vine") ||
		strings.Contains(clean, "trapdoor") || strings.Contains(clean, "pressure_plate")
}

// PlacementOrder returns the cells in stamping order. An explicit
// build_order overrides; otherwise the order is derived layer by layer,
// bottom-up, with solid blocks before the ones that need a block to attach
// to, so nothing is stamped before its support exists.
func (b *Blueprint) PlacementOrder() []Position {
	if len(b.BuildOrder) > 0 {
		return b.BuildOrder
	}
	order := make([]Position, 0, b.Size.X*b.Size.Y*b.Size.Z)
	for y := 0; y < b.Size.Y; y++ {
		var supported []Position
		for z := 0; z < b.Size.Z; z++ {
			for x := 0; x < b.Size.X; x++ {
				pos := Position{x, y, z}
				if needsSupport(b.blockAt(y, x, z).Name) {
					supported = append(supported, pos)
				} else {
					order = append(order, pos)
				}
			}
		}
		order = append(order, supported...)
	}
	return order
}

func (b *Blueprint) blockAt(y, x, z int) Block {
	idx := indexAt(b.Layers[y], z*b.Size.X+x)
	if idx < 0 || idx >= len(b.Palette) {
		return Block{}
	}
	return b.Palette[idx]
}

// materials lists the items a stamp takes, as a chest would hold them, from
// its count of each block.
// listed says a cell's block adds one to the materials: a door is one item for
// its two cells.
func listed(block Block) bool {
	upper := strings.Contains(block.Name, "door") && block.States["upper_block_bit"] == true
	return !upper && Supplied(block)
}

// Hoe is what the materials list for farmland, which is tilled where it lies.
// Any hoe does.
const Hoe = "wooden_hoe"

// Supplied says a chest gives something for the cell: the blocks a unit places,
// and what it tills, sows and pours.
func Supplied(block Block) bool {
	return Takes(block) || block.Name == "farmland" || sows(block) ||
		block.Name == "water" && len(block.States) == 0
}

// sows says a unit can plant the crop: with a bare seed click, or a recipe for
// the states left to choose.
func sows(block Block) bool {
	if !Crop(block.Name) {
		return false
	}
	states := Chosen(block.Name, block.States)
	if len(states) == 0 {
		return true
	}
	_, ok := Recipe(block.Name, states)
	return ok
}

func materials(counts map[string]int) []Material {
	items := map[string]int{}
	for block, n := range counts {
		if block == "farmland" {
			items["dirt"] += n
			items[Hoe] = 1
			continue
		}
		items[Item(block)] += n
	}
	out := make([]Material, 0, len(items))
	for k, v := range items {
		out = append(out, Material{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out
}

func (b *Blueprint) RebuildMaterials() {
	counts := map[string]int{}
	for _, l := range b.Layers {
		for i := range l {
			idx := indexAt(l, i)
			if idx >= 0 && idx < len(b.Palette) {
				block := b.Palette[idx]
				if block.Name != "air" && listed(block) {
					counts[block.Name]++
				}
			}
		}
	}
	b.Materials = materials(counts)
}
