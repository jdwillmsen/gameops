package atlas

import (
	"image"
	"strings"
)

// Look is how a mob whose texture depends on its entity data is put together:
// the picks, taken in order, are painted into one texture of Size that stands
// in for the default layer's, which sits at Base on the sheet.
type Look struct {
	Size  [2]float32 `json:"size"`
	Base  [2]float32 `json:"base"`
	Picks []Pick     `json:"picks"`
}

// Pick is one texture chosen by a number the server sends.
type Pick struct {
	// By names the number: "variant", "mark" or "tier".
	By string `json:"by"`
	// When is a flag, "tamed" or "angry", without which the pick is skipped.
	When string `json:"when,omitempty"`
	// Over paints on what is already there instead of replacing it.
	Over bool `json:"over,omitempty"`
	// Hide lists values of the variant for which the pick is skipped.
	Hide []int `json:"hide,omitempty"`
	// At is where each value's texture sits on the sheet; null draws nothing.
	At []*[2]float32 `json:"at"`

	tex []string
}

type pickRule struct {
	by, when string
	over     bool
	hide     []int
	// keys are the definition's texture names, one per value, in the order the
	// game's render controller numbers them.
	keys []string
}

func named(prefix, suffix, list string) []string {
	keys := strings.Fields(list)
	for i, k := range keys {
		keys[i] = prefix + k + suffix
	}
	return keys
}

const (
	villagerBiomes      = "plains desert jungle savanna snow swamp taiga"
	villagerProfessions = "unskilled farmer fisherman shepherd fletcher librarian cartographer cleric armorer weapon_smith tool_smith butcher leatherworker stonemason nitwit"
	wolfVariants        = "pale ashen black chestnut rusty snowy spotted striped woods"
	catVariants         = "white black red siamese british calico persian ragdoll tabby all_black jellie"
)

var villagerClothes = []pickRule{
	{by: "mark", over: true, keys: named("", "", villagerBiomes)},
	{by: "variant", over: true, keys: named("", "", villagerProfessions)},
}

// lookRules is written out rather than read from the render controllers,
// whose expressions the camera does not evaluate for the game's own mobs.
var lookRules = map[string][]pickRule{
	"minecraft:villager_v2": append(villagerClothes[:len(villagerClothes):len(villagerClothes)],
		// Neither the unemployed nor the nitwit wears a trade badge.
		pickRule{by: "tier", over: true, hide: []int{0, 14}, keys: named("level_", "", "stone iron gold emerald diamond")}),
	"minecraft:zombie_villager_v2": villagerClothes,
	"minecraft:horse": {
		{by: "variant", keys: named("base_", "", "white creamy chestnut brown black gray darkbrown")},
		{by: "mark", over: true, keys: named("markings_", "", "none white whitefield whitedots blackdots")},
	},
	// Anger wins over taming, so it is listed last.
	"minecraft:wolf": {
		{by: "variant", keys: named("", "_default", wolfVariants)},
		{by: "variant", when: "tamed", keys: named("", "_tame", wolfVariants)},
		{by: "variant", when: "angry", keys: named("", "_angry", wolfVariants)},
	},
	"minecraft:cat": {
		{by: "variant", keys: named("", "", catVariants)},
		{by: "variant", when: "tamed", keys: named("", "_tame", catVariants)},
	},
	"minecraft:rabbit":    {{by: "variant", keys: named("", "", "brown white black white_splotched gold salt")}},
	"minecraft:parrot":    {{by: "variant", keys: named("", "", "red_blue blue green yellow_blue grey")}},
	"minecraft:llama":     {{by: "variant", keys: named("", "", "creamy white brown gray")}},
	"minecraft:mooshroom": {{by: "variant", keys: []string{"default", "brown"}}},
	"minecraft:fox":       {{by: "variant", keys: []string{"red", "arctic"}}},
	"minecraft:axolotl":   {{by: "variant", keys: named("", "", "lucy cyan gold wild blue")}},
}

// lookTextures lists the textures the definition's picks can draw with.
func (d entityDef) lookTextures() []string {
	var out []string
	for _, r := range lookRules[d.id] {
		for _, k := range r.keys {
			if p, ok := d.textures.get(k); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

// look resolves the definition's rules. A texture that is missing, or laid out
// for another size than the default, leaves its value undrawn.
func (eb *entityBuilder) look(def entityDef) *Look {
	base, ok := def.defaultTexture()
	if !ok {
		return nil
	}
	baseImg := eb.texture(base)
	if baseImg == nil {
		return nil
	}
	size := baseImg.Bounds().Size()
	out := &Look{Size: [2]float32{float32(size.X), float32(size.Y)}}
	for _, r := range lookRules[def.id] {
		p := Pick{By: r.by, When: r.when, Over: r.over, Hide: r.hide, tex: make([]string, len(r.keys))}
		found := false
		for i, k := range r.keys {
			path, ok := def.textures.get(k)
			if !ok {
				continue
			}
			if img := eb.texture(path); img != nil && img.Bounds().Size() == size {
				p.tex[i], found = path, true
			}
		}
		if found {
			out.Picks = append(out.Picks, p)
		}
	}
	if len(out.Picks) == 0 {
		return nil
	}
	return out
}

// use marks every texture the picks draw with as needed on the sheet.
func (l *Look) use(used, imgs map[string]*image.NRGBA) {
	for _, p := range l.Picks {
		for _, t := range p.tex {
			if t != "" {
				used[t] = imgs[t]
			}
		}
	}
}

func (l *Look) place(base placement, at map[string]placement) {
	l.Base = [2]float32{float32(base.x), float32(base.y)}
	for i, p := range l.Picks {
		l.Picks[i].At = make([]*[2]float32, len(p.tex))
		for j, t := range p.tex {
			if pl, ok := at[t]; ok && t != "" {
				l.Picks[i].At[j] = &[2]float32{float32(pl.x), float32(pl.y)}
			}
		}
	}
}
