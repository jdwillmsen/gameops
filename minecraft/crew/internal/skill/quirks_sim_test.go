package skill

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/quirks"
)

// quirkServer answers clicks as the lab did when the placement table was
// calibrated: the state comes from the face, the hit and the look, a second
// click adds to what counts up, and a click on what can be set sets it.
type quirkServer struct {
	r     *rig
	cw    clickWorld
	items map[int32]string
	// deaf ignores the clicks that would set a lever or a repeater.
	deaf bool
}

var quirkFaces = []string{"bottom", "top", "north", "south", "west", "east"}

var cardinals = []string{"south", "west", "north", "east"}

var countState = map[string]string{"candle": "candles", "sea_pickle": "cluster_count", "snow_layer": "height", "turtle_egg": "turtle_egg_count"}

func (q *quirkServer) click(u *protocol.UseItemTransactionData) {
	w, states := q.cw.simWorld, q.cw.states
	held := &q.r.inv[u.HotBarSlot]
	item := q.items[held.item]
	on, clicked := u.BlockPosition, w[u.BlockPosition]
	face := quirkFaces[u.BlockFace]
	if clicked == "" || clicked == "air" {
		return
	}
	set := func(k string, v any) {
		next := maps.Clone(states[on])
		next[k] = v
		states[on] = next
	}
	if !q.r.sneaking {
		switch {
		case q.deaf && (clicked == "lever" || clicked == "unpowered_repeater"):
			return
		case clicked == "unpowered_repeater":
			d, _ := stateInt(states[on]["repeater_delay"])
			set("repeater_delay", int32((d+1)%4))
			return
		case clicked == "unpowered_comparator":
			d, _ := stateInt(states[on]["output_subtract_bit"])
			set("output_subtract_bit", int32(1-d))
			return
		case clicked == "lever" || clicked == "trapdoor" || clicked == "fence_gate" || clicked == "wooden_door":
			d, _ := stateInt(states[on]["open_bit"])
			// A gate swings away from whoever opens it, turning to face their way.
			if way := cardinals[(int(q.r.Actuator.Pose().Yaw+360+45)/90)%4]; clicked == "fence_gate" && d == 0 &&
				way == cardinals[(slices.Index(cardinals, states[on]["minecraft:cardinal_direction"].(string))+2)%4] {
				set("minecraft:cardinal_direction", way)
			}
			set("open_bit", d == 0)
			return
		case clicked == "chest" || clicked == "furnace":
			return
		}
	}
	if held.count == 0 {
		return
	}
	switch {
	case strings.HasSuffix(item, "_hoe"):
		if u.BlockFace == 1 && (clicked == "dirt" || clicked == "grass_block") && w[above(on)] == "air" {
			w[on], states[on] = "farmland", map[string]any{"moisturized_amount": int32(0)}
		}
		return
	case clicked == item && countState[item] != "":
		key := countState[item]
		if item == "turtle_egg" {
			if i := slices.Index(eggCounts, states[on][key].(string)); i < len(eggCounts)-1 {
				set(key, eggCounts[i+1])
				q.spend(u, held)
			}
			return
		}
		n, _ := stateInt(states[on][key])
		set(key, int32(n+1))
		q.spend(u, held)
		return
	case clicked == item && strings.HasSuffix(item, "_slab") && (u.BlockFace == 1 && states[on]["minecraft:vertical_half"] == "bottom" ||
		u.BlockFace == 0 && states[on]["minecraft:vertical_half"] == "top") && u.ClickedPosition[1] == 0.5:
		w[on] = strings.TrimSuffix(item, "_slab") + "_double_slab"
		q.spend(u, held)
		return
	}
	off := [3]int32{}
	if face != "" {
		off = faces[face].off
	}
	at := protocol.BlockPos{on.X() + off[0], on.Y() + off[1], on.Z() + off[2]}
	if w[at] != "air" {
		return
	}
	yaw := (int(q.r.Actuator.Pose().Yaw+360+45) / 90 * 90) % 360
	block, props := q.landed(item, face, u.ClickedPosition[1], yaw)
	if block == "" || block == "wheat" && clicked != "farmland" {
		return
	}
	// Both cells have to be free, or neither half goes in.
	switch {
	case (strings.HasSuffix(block, "_door") || block == "sunflower" || block == "tall_grass") && w[above(at)] != "air":
		return
	case block == "bed":
		d, _ := stateInt(props["direction"])
		head := [4][3]int32{{0, 0, 1}, {-1, 0, 0}, {0, 0, -1}, {1, 0, 0}}[d]
		if w[protocol.BlockPos{at.X() + head[0], at.Y(), at.Z() + head[2]}] != "air" {
			return
		}
	}
	w[at], states[at] = block, props
	second := func(p protocol.BlockPos, key string) {
		props[key] = false
		next := maps.Clone(props)
		next[key] = true
		w[p], states[p] = block, next
	}
	switch {
	case strings.HasSuffix(block, "_door") || block == "sunflower" || block == "tall_grass":
		second(above(at), "upper_block_bit")
	case block == "bed":
		d, _ := stateInt(props["direction"])
		head := [4][3]int32{{0, 0, 1}, {-1, 0, 0}, {0, 0, -1}, {1, 0, 0}}[d]
		second(protocol.BlockPos{at.X() + head[0], at.Y(), at.Z() + head[2]}, "head_piece_bit")
	}
	q.spend(u, held)
}

func (q *quirkServer) spend(u *protocol.UseItemTransactionData, held *slotStack) {
	if held.count--; held.count == 0 {
		*held = slotStack{}
	}
	q.r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(u.HotBarSlot), NewItem: instance(*held)})
}

// landed is the block an item becomes and its states.
func (q *quirkServer) landed(item, face string, hit float32, yaw int) (string, map[string]any) {
	upper := face == "bottom" || face != "top" && hit > 0.5
	switch {
	case item == "water_bucket":
		return "water", map[string]any{"liquid_depth": int32(0)}
	case item == "wheat_seeds":
		return "wheat", map[string]any{"growth": int32(0)}
	case strings.HasSuffix(item, "_stairs"):
		return item, map[string]any{"weirdo_direction": map[int]int32{270: 0, 90: 1, 0: 2, 180: 3}[yaw], "upside_down_bit": upper}
	case strings.HasSuffix(item, "_slab"):
		half := "bottom"
		if upper {
			half = "top"
		}
		return item, map[string]any{"minecraft:vertical_half": half}
	}
	table, err := place.Default()
	if err != nil {
		q.r.t.Fatal(err)
	}
	name := item
	if item == "repeater" || item == "comparator" {
		name = "unpowered_" + item
	}
	b := table.Blocks[name]
	if b == nil {
		return name, map[string]any{}
	}
	byYaw := map[string]bool{"wooden_door": true, "iron_door": true, "fence_gate": true, "furnace": true, "chest": true,
		"unpowered_repeater": true, "unpowered_comparator": true, "bed": true, "trapdoor": true}
	byFace := map[string]bool{"oak_log": true, "torch": true, "ladder": true, "stone_button": true, "lever": true}
	for _, e := range b.States {
		up, hasUp := e.State["upside_down_bit"]
		switch {
		case byYaw[name] && e.Recipe.Yaw != yaw:
		case byFace[name] && e.Recipe.Face != face:
		case name == "lever" && (face == "top" || face == "bottom") && e.Recipe.Yaw%180 != yaw%180:
		case hasUp && !sameState(up, upper):
		default:
			props := maps.Clone(e.State)
			if name == "trapdoor" {
				props["open_bit"] = false
			}
			return name, props
		}
	}
	q.r.t.Logf("no state for %s clicked on %s at yaw %d", item, face, yaw)
	return "", nil
}

// quirkRun stamps one page on a stone floor and returns the world it made.
func quirkRun(t *testing.T, page quirks.Page, faults ...func(*quirkServer)) (clickWorld, []BuildCell, BuildReport) {
	t.Helper()
	size := page.Blueprint.Size
	w := flatWorld(int32(max(size.X, size.Z) + 2))
	w.fill("stone", 0, -1, 0, int32(size.X+1), 0, int32(size.Z+1))
	cw := clickWorld{w, map[protocol.BlockPos]map[string]any{}}
	r := creativeRig(t, w, 0, 1, 0)

	items := slices.Clone(itemTable)
	q := &quirkServer{r: r, cw: cw, items: map[int32]string{}}
	r.moreCreative = map[int32]uint32{}
	for _, e := range items {
		q.items[int32(e.RuntimeID)] = strings.TrimPrefix(e.Name, "minecraft:")
	}
	add := func(name string) {
		if slices.ContainsFunc(items, func(e protocol.ItemEntry) bool { return e.Name == "minecraft:"+name }) {
			return
		}
		id := int32(1000 + len(items))
		items = append(items, protocol.ItemEntry{Name: "minecraft:" + name, RuntimeID: int16(id)})
		q.items[id] = name
	}
	for _, c := range page.Cells {
		add(blueprint.Item(c.Block))
		if half, ok := strings.CutSuffix(c.Block, "_double_slab"); ok {
			add(half + "_slab")
		}
	}
	add("iron_hoe")
	add("wheat_seeds")
	for id := range q.items {
		if _, ok := creativeIDs[id]; !ok {
			r.moreCreative[id] = uint32(2000 + id)
		}
	}
	r.tracker.ItemNames(items)
	r.Actuator.ItemNames(items)
	r.goCreative()
	for _, f := range faults {
		f(q)
	}
	r.onUse = q.click
	cells := BlueprintCells(page.Blueprint, protocol.BlockPos{0, 0, 0}, 0)
	b := NewBuild(cw, r.self, BuildSpec{Cells: cells}, WithScaffold(record(t)))
	if st, err := r.run(b, 60000); st != Done || err != nil {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
	return cw, cells, b.Report()
}

// Every cell of the quirks set is right, or the build says it left it out.
func TestBuildStampsTheQuirks(t *testing.T) {
	t.Parallel()
	pages, err := quirks.Pages()
	if err != nil {
		t.Fatal(err)
	}
	wrong, reported := map[string]int{}, map[string]int{}
	for _, page := range pages {
		cw, _, rep := quirkRun(t, page)
		for block, n := range rep.SkippedState {
			reported[block] += n
		}
		for block, n := range rep.SkippedItem {
			reported[block] += n
		}
		for _, c := range page.Cells {
			at := protocol.BlockPos{int32(c.Pos.X), int32(c.Pos.Y), int32(c.Pos.Z)}
			name, props := cw.simWorld[at], cw.states[at]
			if name == "air" {
				props = nil
			}
			ok := name == c.Block
			for k, want := range c.States {
				ok = ok && sameState(props[k], want)
			}
			// One placement makes both halves of a door, and is reported once.
			if up, _ := stateInt(c.States["upper_block_bit"]); !ok && up == 0 {
				wrong[c.Block]++
				t.Logf("%s: %s is %s", c.Kind, quirks.Spell(c.Block, c.States), quirks.Spell(name, props))
			}
		}
	}
	for block, n := range wrong {
		if reported[block] < n {
			t.Errorf("%s: %d cells wrong, %d reported", block, n, reported[block])
		}
	}
	if len(reported) > 0 {
		t.Errorf("a creative unit left out %v", reported)
	}
}

// A click the server does not take leaves no block in the wrong state.
func TestBuildRemovesABlockItCannotSet(t *testing.T) {
	t.Parallel()
	pages, err := quirks.Pages()
	if err != nil {
		t.Fatal(err)
	}
	cw, cells, rep := quirkRun(t, pages[0], func(q *quirkServer) { q.deaf = true })
	if rep.SkippedState["lever"] != 1 {
		t.Errorf("report %+v", rep)
	}
	for _, c := range cells {
		if c.Block == "lever" && sameState(c.States["open_bit"], true) && cw.simWorld[c.Pos] != "air" {
			t.Errorf("the lever that could not be thrown is %v", cw.states[c.Pos])
		}
	}
}

// What stands where a second half goes is cleared, as a repair would.
func TestBuildClearsTheSecondHalfsCell(t *testing.T) {
	t.Parallel()
	pages, err := quirks.Pages()
	if err != nil {
		t.Fatal(err)
	}
	var head, upper protocol.BlockPos
	for _, c := range pages[0].Cells {
		at := protocol.BlockPos{int32(c.Pos.X), int32(c.Pos.Y), int32(c.Pos.Z)}
		switch {
		case c.Block == "bed" && sameState(c.States["head_piece_bit"], true):
			head = at
		case c.Block == "iron_door" && sameState(c.States["upper_block_bit"], true):
			upper = at
		}
	}
	cw, _, rep := quirkRun(t, pages[0], func(q *quirkServer) {
		q.cw.simWorld[head], q.cw.simWorld[upper] = "stone", "stone"
	})
	if cw.simWorld[head] != "bed" || cw.simWorld[upper] != "iron_door" || len(rep.SkippedState) > 0 {
		t.Errorf("head %s, upper %s, report %+v", cw.simWorld[head], cw.simWorld[upper], rep)
	}
}
