package blueprint

import (
	"maps"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// clickStates are the states a placement gets from the click alone: a block
// set on the top face of the one below it. Anything else (stair facing, log
// axis, slab half) takes a recipe from the placement table.
var clickStates = map[string]any{"torch_facing_direction": "top"}

// faces are the sides a click can name.
var faces = map[string]bool{"bottom": true, "top": true, "north": true, "south": true, "west": true, "east": true}

// gameSet names the state the game changes by itself once the block is in the
// world: farmland wets beside water, and a crop ripens. No click chooses it.
var gameSet = map[string]string{
	"farmland": "moisturized_amount",
	"wheat":    "growth", "carrots": "growth", "potatoes": "growth", "beetroot": "growth",
	"pumpkin_stem": "growth", "melon_stem": "growth",
}

// Chosen is the states a placement answers for: all but the one the game sets.
func Chosen(block string, states map[string]any) map[string]any {
	key, ok := gameSet[block]
	if _, has := states[key]; !ok || !has {
		return states
	}
	out := maps.Clone(states)
	delete(out, key)
	return out
}

// Crop says the block is planted from a seed, and stands only on farmland.
func Crop(block string) bool { return gameSet[block] == "growth" }

// ClickDerivable says every state the block asks for is one the click gives.
func ClickDerivable(states map[string]any) bool {
	for k, v := range states {
		if want, ok := clickStates[k]; !ok || want != v {
			return false
		}
	}
	return true
}

// Recipe is the click that gives a block its states. A recipe that needs
// flying, and the halves of a two-block item that the other half's click makes,
// have none.
func Recipe(block string, states map[string]any) (place.Recipe, bool) {
	for _, half := range []string{"upper_block_bit", "head_piece_bit"} {
		if v, ok := states[half]; ok && !unset(v) {
			return place.Recipe{}, false
		}
	}
	r, ok := place.Lookup(block, states)
	if !ok || r.Stand != "" || !faces[r.Support] || !faces[r.Face] {
		return place.Recipe{}, false
	}
	return r, true
}

// unset reads a flag that a blueprint may write as a boolean or a number.
func unset(v any) bool {
	switch v {
	case false, 0, uint8(0), int32(0), float64(0):
		return true
	}
	return false
}

// Takes says a unit places the block, and so takes its item from a materials
// chest. Listing the others would ask for items nothing uses.
func Takes(block Block) bool {
	if Unplaceable(block.Name) {
		return false
	}
	if ClickDerivable(block.States) {
		return true
	}
	_, ok := Recipe(block.Name, block.States)
	return ok
}
