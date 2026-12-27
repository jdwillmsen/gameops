package main

import (
	"testing"
)

// A weapon a mob spawns with may still be one a player lost once it carries a
// name or an enchantment.
func TestNamedOrEnchantedWeaponIsCarried(t *testing.T) {
	for _, weapon := range []string{"minecraft:trident", "minecraft:bow", "minecraft:crossbow", "minecraft:golden_sword"} {
		for name, c := range map[string]struct {
			tag  map[string]any
			want actorClass
		}{
			"plain":     {nil, classWild},
			"worn down": {map[string]any{"Damage": int32(3)}, classWild},
			"named":     {map[string]any{"display": map[string]any{"Name": "Old Faithful"}}, classCarrying},
			"enchanted": {map[string]any{"ench": []any{map[string]any{"id": int16(17), "lvl": int16(3)}}}, classCarrying},
		} {
			for _, hand := range []string{"Mainhand", "Offhand"} {
				item := map[string]any{"Name": weapon, "Count": uint8(1)}
				if c.tag != nil {
					item["tag"] = c.tag
				}
				if got := classify([]byte(actor(t, 1, map[string]any{hand: []any{item}}))); got != c.want {
					t.Errorf("%s %s in %s: class = %v, want %v", name, weapon, hand, got, c.want)
				}
			}
		}
	}
}
