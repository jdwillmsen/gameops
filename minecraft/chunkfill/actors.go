package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// wildMobs spawn and despawn on their own and cannot be owned. Everything not
// named here is protected, so an entity from a newer version or an add-on is too.
var wildMobs = map[string]bool{}

// naturalItems are what a mob of that list may hold from spawning. Anything
// else it holds or wears may be a player's, picked up.
var naturalItems = map[string]bool{}

func init() {
	for _, s := range strings.Fields("zombie husk drowned skeleton stray bogged creeper spider cave_spider " +
		"enderman witch slime magma_cube phantom zombie_pigman silverfish bat squid glow_squid cod salmon " +
		"pufferfish tropicalfish ghast blaze hoglin xp_orb") {
		wildMobs["minecraft:"+s] = true
	}
	for _, s := range strings.Fields("bow crossbow trident golden_sword golden_axe stone_sword fishing_rod nautilus_shell") {
		naturalItems["minecraft:"+s] = true
	}
}

type actorClass int

const (
	// classWild spawns and despawns on its own; a replaced chunk loses it.
	classWild actorClass = iota
	// classCarrying is a wild mob holding or wearing what may have been a
	// player's. Nothing owns the mob, so it is kept where it is, not removed.
	classCarrying
	// classOwned is something a player could own or have placed.
	classOwned
)

// protected reports whether undo must never delete the record.
func protected(v []byte) bool { return classify(v) != classWild }

// classify takes a record that cannot be read to be owned.
func classify(v []byte) actorClass {
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(bytes.NewReader(v), nbt.LittleEndian).Decode(&m); err != nil {
		return classOwned
	}
	if id, _ := m["identifier"].(string); !wildMobs[id] {
		return classOwned
	}
	if s, _ := m["CustomName"].(string); s != "" {
		return classOwned
	}
	for _, k := range []string{"IsTamed", "Chested", "Saddled"} {
		if b, ok := m[k].(uint8); ok && b != 0 {
			return classOwned
		}
	}
	for _, k := range []string{"OwnerNew", "LeasherID"} {
		if n, ok := m[k].(int64); ok && n != -1 && n != 0 {
			return classOwned
		}
	}
	for _, k := range []string{"ChestItems", "LinksTag"} {
		if list, _ := m[k].([]any); slices.ContainsFunc(list, func(e any) bool {
			item, ok := e.(map[string]any)
			count, _ := item["Count"].(uint8)
			return k == "LinksTag" || !ok || item["Name"] != "" && count != 0
		}) {
			return classOwned
		}
	}
	for _, k := range []string{"Armor", "Mainhand", "Offhand"} {
		list, _ := m[k].([]any)
		for _, e := range list {
			item, ok := e.(map[string]any)
			if !ok {
				return classOwned
			}
			name, _ := item["Name"].(string)
			count, _ := item["Count"].(uint8)
			if name == "" || count == 0 {
				continue
			}
			held := k == "Mainhand" || k == "Offhand"
			if !held || !naturalItems[name] || handled(item) {
				return classCarrying
			}
		}
	}
	return classWild
}

// handled reports a name or an enchantment on an item. A few mobs can spawn
// with enchanted gear, but keeping such a mob loses nothing.
func handled(item map[string]any) bool {
	v, ok := item["tag"]
	if !ok {
		return false
	}
	tag, ok := v.(map[string]any)
	if !ok {
		return true
	}
	if _, enchanted := tag["ench"]; enchanted {
		return true
	}
	display, _ := tag["display"].(map[string]any)
	_, named := display["Name"]
	return named
}

// pin is the fingerprint a list line carries: the chunk's blocks and block
// entities, and every owned actor it lists. Wild mobs come and go all the
// time and are left out, so they alone do not make a reviewed list stale.
func pin(w *world, c chunk, r records) (string, error) {
	v, err := w.get(c.digestKey())
	if err != nil {
		return "", err
	}
	ids := splitIDs(v)
	slices.Sort(ids)
	var actors []string
	for _, id := range ids {
		rec, err := w.get([]byte(actorPrefix + id))
		if err != nil {
			return "", err
		}
		if rec != nil && classify(rec) == classOwned {
			actors = append(actors, fmt.Sprintf("%x %d %s\n", id, len(rec), rec))
		}
	}
	return fingerprint(c, r, actors...), nil
}
