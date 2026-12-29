package skill

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

// follow is a cell no one click makes: it is placed as base, then clicked
// until it shows what the plan asks for.
type follow struct {
	base BuildCell
	// key is the state the further clicks change, or empty for a double slab,
	// which a second slab on the first one makes.
	key string
	// face is the side of the standing block the further clicks are made on.
	face string
}

var cardinalYaw = map[string]float32{"south": 0, "west": 90, "north": 180, "east": 270}

// maxFollows bounds the further clicks on one cell, above the seven that a
// full stack of snow takes.
const maxFollows = 10

// followUp is how a cell is made by clicking what stands in it.
func followUp(c BuildCell) (follow, bool) {
	if f, ok := doubled(c); ok {
		return f, true
	}
	for key, first := range counts(c.Block) {
		want, has := c.States[key]
		if !has || sameState(want, first) {
			continue
		}
		base := c
		base.States = maps.Clone(c.States)
		base.States[key] = first
		return follow{base: base, key: key, face: "top"}, true
	}
	for key, first := range settings {
		want, has := c.States[key]
		if !has || !settable(c.Block, key) || sameState(want, first) {
			continue
		}
		base := c
		base.States = maps.Clone(c.States)
		base.States[key] = first
		return follow{base: base, key: key, face: "top"}, true
	}
	return follow{}, false
}

// counts is each state of the block that goes up by one for every further item
// put into its cell, with the value the first one gives.
func counts(block string) map[string]any {
	switch {
	case block == "candle" || strings.HasSuffix(block, "_candle"):
		return map[string]any{"candles": int32(0)}
	case block == "sea_pickle":
		return map[string]any{"cluster_count": int32(0)}
	case block == "snow_layer":
		return map[string]any{"height": int32(0)}
	case block == "turtle_egg":
		return map[string]any{"turtle_egg_count": eggCounts[0]}
	}
	return nil
}

// eggCounts spells the turtle egg's count, which is a word and not a number.
var eggCounts = []string{"one_egg", "two_egg", "three_egg", "four_egg"}

// countOf reads a state that counts up as a number.
func countOf(v any) (int64, bool) {
	if s, ok := v.(string); ok {
		i := slices.Index(eggCounts, s)
		return int64(i), i >= 0
	}
	return stateInt(v)
}

// doubled is a double slab, made from the single one whose open side the second
// goes on.
func doubled(c BuildCell) (follow, bool) {
	if !strings.HasSuffix(c.Block, "_slab") || !strings.Contains(c.Block, "double_") {
		return follow{}, false
	}
	half, face := "bottom", "top"
	if c.States["minecraft:vertical_half"] == "top" {
		half, face = "top", "bottom"
	}
	base := c
	base.Block = strings.Replace(c.Block, "double_", "", 1)
	base.States = map[string]any{"minecraft:vertical_half": half}
	return follow{base: base, face: face}, true
}

// settings is each state a click on the placed block turns, with the value it
// is placed in.
var settings = map[string]any{"repeater_delay": int32(0), "output_subtract_bit": false, "open_bit": false}

// settable says a player's click turns the state. What is made of iron takes a
// redstone signal instead.
func settable(block, key string) bool {
	switch key {
	case "repeater_delay":
		return block == "unpowered_repeater"
	case "output_subtract_bit":
		return block == "unpowered_comparator"
	}
	if strings.HasPrefix(block, "iron_") {
		return false
	}
	return block == "lever" || block == "fence_gate" || strings.HasSuffix(block, "_fence_gate") ||
		strings.HasSuffix(block, "trapdoor") || strings.HasSuffix(block, "_door")
}

// left is how many clicks the cell still needs. It reports false when what
// stands there is not on the way to what is planned.
func (f follow) left(world StateWorld, want BuildCell) (int, bool) {
	name, props, known := world.State(want.Pos)
	if f.key == "" {
		single := known && name == f.base.Block && props != nil && sameState(props["minecraft:vertical_half"], f.base.States["minecraft:vertical_half"])
		return 1, single
	}
	if !known || name != f.base.Block || props == nil {
		return 0, false
	}
	for k, v := range f.base.States {
		if k != f.key && !sameState(props[k], v) {
			return 0, false
		}
	}
	have, ok := countOf(props[f.key])
	aim, okAim := countOf(want.States[f.key])
	if !ok || !okAim {
		return 0, false
	}
	if f.key == "repeater_delay" {
		return int((aim - have + 4) % 4), true
	}
	if _, counted := counts(want.Block)[f.key]; counted {
		return int(aim - have), have <= aim
	}
	if have == aim {
		return 0, true
	}
	return 1, true
}

// planFollow queues a cell that takes further clicks. Only a creative unit
// makes them: a materials chest is not asked for what they use up.
func (b *Build) planFollow(a Actuator, i int, c BuildCell) bool {
	if _, can := a.(blockClicker); !can || !b.self().Creative {
		return false
	}
	if _, can := b.world.(StateWorld); !can {
		return false
	}
	f, ok := followUp(c)
	if !ok || a.ItemTable()[blueprint.Item(f.base.Block)] == 0 {
		return false
	}
	r, ok := tableRecipe(f.base)
	if !ok {
		return false
	}
	if b.follows == nil {
		b.follows = map[int]follow{}
	}
	b.follows[i] = f
	b.clickWith(i, r)
	b.queue = append(b.queue, i)
	return true
}

// followCell clicks the cell's block once more and waits to see it change.
func (b *Build) followCell(a Actuator) outcome {
	c, f := b.cell(), b.follows[b.cur]
	if b.matches(c) {
		return b.verify(c)
	}
	left, on := f.left(b.world.(StateWorld), c)
	ck := &b.click
	if ck.clicked && on && left < ck.left {
		ck.clicked, ck.looked, ck.waited = false, 0, 0
	}
	pose := a.Pose()
	// A block that will not come out as planned is taken away, not left wrong.
	if !on || ck.waited > answerTicks || ck.clicks >= maxFollows ||
		!ck.clicked && centre(c.Pos).Sub(eyeOf(pose.Feet)).Len() > placeReach {
		return b.discard(c)
	}
	if !ck.clicked {
		if ck.looked >= lookTicks {
			hit := mgl32.Vec3{0.5, 1, 0.5}
			switch {
			// A slab fills half its cell, so both its open sides are midway up.
			case f.key == "":
				hit[1] = 0.5
			case f.face == "bottom":
				hit[1] = 0
			}
			switch err := a.(blockClicker).ClickBlock(c.Pos, faces[f.face].face, hit, blueprint.Item(f.base.Block)); {
			case errors.Is(err, act.ErrItemMoving):
			case err != nil:
				return outcome{st: Failed, err: fmt.Errorf("setting %s: %w", c.Block, err)}
			default:
				ck.clicked, ck.left = true, left
				ck.clicks++
			}
		}
		ck.looked++
	}
	ck.waited++
	// Sneaking, the click would place the held block instead of using this one.
	look := act.Input{Yaw: pose.Yaw, Pitch: pose.Pitch}
	// A gate swings away from whoever opens it, taking their facing if it has
	// to turn, so it is opened looking the way it is to face.
	if way, ok := c.States["minecraft:cardinal_direction"].(string); ok && strings.HasSuffix(c.Block, "fence_gate") {
		look.Yaw = cardinalYaw[way]
	}
	if err := a.Tick(look); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}
