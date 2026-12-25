package camera

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

// renderName is a block's name for the camera. The page cannot see block
// states, so the blocks whose look depends on one carry their boxes in the
// name: a slab in the top half, a stair facing any way and every door and
// trapdoor would otherwise be drawn in one fixed pose, leaving a hole where
// the block really is. Boxes come from the same table the unit's pathing uses,
// in sixteenths of a block. A block the page builds itself, such as a ladder or
// a lantern, carries the state instead.
func renderName(name string, props map[string]any) string {
	var boxes []shape.Box
	base := strings.TrimPrefix(name, "minecraft:")
	switch {
	case strings.Contains(base, "double_slab"):
		return name
	case strings.HasSuffix(base, "_slab"):
		if v, _ := props["minecraft:vertical_half"].(string); v != "top" {
			return name
		}
		boxes = shape.Boxes(base, props)
	case strings.HasSuffix(base, "_stairs"), strings.HasSuffix(base, "_trapdoor"), base == "trapdoor",
		strings.HasSuffix(base, "_door"):
		boxes = shape.Boxes(base, props)
	case base == "fence_gate", strings.HasSuffix(base, "_fence_gate"):
		boxes = gateBoxes(props)
	case base == "fence", strings.HasSuffix(base, "_fence"):
		boxes = fenceBoxes(props)
	case strings.HasSuffix(base, "_pane"), strings.HasSuffix(base, "_bars"):
		boxes = paneBoxes(props)
	case strings.HasSuffix(base, "_wall"):
		boxes = wallBoxes(props)
	case strings.HasSuffix(base, "_button"):
		boxes = buttonBoxes(props)
	case base == "lever":
		dir, _ := props["lever_direction"].(string)
		return name + "@" + dir + "," + strconv.Itoa(stateInt(props, "open_bit"))
	case base == "bell", base == "grindstone":
		at, _ := props["attachment"].(string)
		return name + "@" + at + "," + strconv.Itoa(stateInt(props, "direction"))
	case base == "brewing_stand":
		s := name + "@"
		for _, slot := range []string{"a", "b", "c"} {
			s += strconv.Itoa(stateInt(props, "brewing_stand_slot_"+slot+"_bit"))
		}
		return s
	case base == "wheat", base == "carrots", base == "potatoes", base == "beetroot",
		base == "torchflower_crop", base == "sweet_berry_bush":
		return name + "@" + strconv.Itoa(stateInt(props, "growth"))
	case base == "melon_stem", base == "pumpkin_stem":
		return fmt.Sprintf("%s@%d,%d", name, stateInt(props, "growth"), stateInt(props, "facing_direction"))
	case base == "pitcher_crop":
		return fmt.Sprintf("%s@%d,%d", name, stateInt(props, "growth"), stateInt(props, "upper_block_bit"))
	case base == "cocoa":
		return fmt.Sprintf("%s@%d,%d", name, stateInt(props, "age"), stateInt(props, "direction"))
	case base == "nether_wart", base == "chorus_flower":
		return name + "@" + strconv.Itoa(stateInt(props, "age"))
	case strings.HasSuffix(base, "hanging_sign"):
		return fmt.Sprintf("%s@%d,%d,%d,%d", name, stateInt(props, "hanging"), stateInt(props, "attached_bit"),
			stateInt(props, "facing_direction"), stateInt(props, "ground_sign_direction"))
	case strings.HasSuffix(base, "standing_sign"), base == "standing_banner":
		return name + "@" + strconv.Itoa(stateInt(props, "ground_sign_direction"))
	case strings.HasSuffix(base, "wall_sign"), base == "wall_banner",
		strings.HasSuffix(base, "_skull"), base == "skull", strings.HasSuffix(base, "_head") && !strings.Contains(base, "piston"):
		return name + "@" + strconv.Itoa(stateInt(props, "facing_direction"))
	case base == "snow_layer":
		// The collision box is a layer lower than the picture.
		h := stateInt(props, "height")
		boxes = []shape.Box{{Max: [3]float32{1, float32(h+1) / 8, 1}}}
	case base == "lantern", strings.HasSuffix(base, "_lantern") && base != "sea_lantern":
		return name + "@" + strconv.Itoa(stateInt(props, "hanging"))
	case base == "chain", strings.HasSuffix(base, "_chain"):
		axis, _ := props["pillar_axis"].(string)
		return name + "@" + axis
	case base == "ladder", base == "end_rod", strings.HasSuffix(base, "lightning_rod"):
		return name + "@" + strconv.Itoa(stateInt(props, "facing_direction"))
	case base == "rail", base == "golden_rail", base == "detector_rail", base == "activator_rail":
		s := name + "@" + strconv.Itoa(stateInt(props, "rail_direction"))
		if stateInt(props, "rail_data_bit") != 0 {
			s += "p"
		}
		return s
	case base == "bed":
		return fmt.Sprintf("%s@%d,%d", name, stateInt(props, "direction"), stateInt(props, "head_piece_bit"))
	case base == "chest", base == "trapped_chest", base == "ender_chest":
		facing, _ := props["minecraft:cardinal_direction"].(string)
		return name + "@" + facing
	case base == "campfire", base == "soul_campfire":
		facing, _ := props["minecraft:cardinal_direction"].(string)
		return name + "@" + facing + "," + strconv.Itoa(1-stateInt(props, "extinguished"))
	case base == "candle", strings.HasSuffix(base, "_candle"):
		return fmt.Sprintf("%s@%d,%d", name, stateInt(props, "candles"), stateInt(props, "lit"))
	case base == "amethyst_cluster", strings.HasSuffix(base, "_amethyst_bud"):
		face, _ := props["minecraft:block_face"].(string)
		return name + "@" + face
	case base == "pointed_dripstone":
		thickness, _ := props["dripstone_thickness"].(string)
		return name + "@" + thickness + "," + strconv.Itoa(stateInt(props, "hanging"))
	case base == "big_dripleaf":
		return name + "@" + strconv.Itoa(stateInt(props, "big_dripleaf_head"))
	default:
		return name
	}
	if len(boxes) == 0 {
		return name
	}
	var b strings.Builder
	b.WriteString(name)
	for i, box := range boxes {
		if i == 0 {
			b.WriteByte('@')
		} else {
			b.WriteByte(';')
		}
		for k := 0; k < 6; k++ {
			v := float64(box.Min[k%3])
			if k >= 3 {
				// Fence and wall collision rises past the block; the picture
				// does not.
				v = math.Min(float64(box.Max[k%3]), 1)
			}
			if k > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(int(math.Round(v * 16))))
		}
	}
	return b.String()
}

func stateInt(props map[string]any, key string) int {
	switch v := props[key].(type) {
	case int32:
		return int(v)
	case int:
		return v
	case uint8:
		return int(v)
	case bool:
		if v {
			return 1
		}
	}
	return 0
}
