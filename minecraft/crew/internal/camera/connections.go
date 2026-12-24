package camera

import "github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"

// What a fence, pane, wall or gate looks like, from the connections the server
// states. The pathing table is no use here: it raises these past their block
// and drops an open gate altogether.

// px is a box given in sixteenths of a block.
func px(x0, y0, z0, x1, y1, z1 float32) shape.Box {
	return shape.Box{Min: [3]float32{x0 / 16, y0 / 16, z0 / 16}, Max: [3]float32{x1 / 16, y1 / 16, z1 / 16}}
}

// run is a box along one side of the middle: from the block's edge inwards to
// reach, spanning lo to hi across.
func run(side string, reach, lo, hi, y0, y1 float32) shape.Box {
	switch side {
	case "north":
		return px(lo, y0, 0, hi, y1, reach)
	case "south":
		return px(lo, y0, 16-reach, hi, y1, 16)
	case "west":
		return px(0, y0, lo, reach, y1, hi)
	}
	return px(16-reach, y0, lo, 16, y1, hi)
}

var sides = [...]string{"north", "south", "west", "east"}

func fenceBoxes(props map[string]any) []shape.Box {
	out := []shape.Box{px(6, 0, 6, 10, 16, 10)}
	for _, s := range sides {
		if stateInt(props, "minecraft:connection_"+s) != 0 {
			out = append(out, run(s, 6, 7, 9, 6, 9), run(s, 6, 7, 9, 12, 15))
		}
	}
	return out
}

func paneBoxes(props map[string]any) []shape.Box {
	out := []shape.Box{px(7, 0, 7, 9, 16, 9)}
	for _, s := range sides {
		if stateInt(props, "minecraft:connection_"+s) != 0 {
			out = append(out, run(s, 7, 7, 9, 0, 16))
		}
	}
	return out
}

func wallBoxes(props map[string]any) []shape.Box {
	var out []shape.Box
	// Without a post the sides meet in the middle.
	reach := float32(8)
	if stateInt(props, "wall_post_bit") != 0 {
		out, reach = append(out, px(4, 0, 4, 12, 16, 12)), 4
	}
	for _, s := range sides {
		switch v, _ := props["wall_connection_type_"+s].(string); v {
		case "short":
			out = append(out, run(s, reach, 5, 11, 0, 14))
		case "tall":
			out = append(out, run(s, reach, 5, 11, 0, 16))
		}
	}
	return out
}

func gateBoxes(props map[string]any) []shape.Box {
	// A gate set into a wall sits lower, to meet it.
	drop := float32(0)
	if stateInt(props, "in_wall_bit") != 0 {
		drop = 3
	}
	// Built facing south, across x. Each entry is x0, y0, z0, x1, y1, z1.
	parts := [][6]float32{{0, 5, 7, 2, 16, 9}, {14, 5, 7, 16, 16, 9}}
	if stateInt(props, "open_bit") == 0 {
		parts = append(parts, [6]float32{6, 6, 7, 10, 15, 9},
			[6]float32{2, 6, 7, 6, 9, 9}, [6]float32{2, 12, 7, 6, 15, 9},
			[6]float32{10, 6, 7, 14, 9, 9}, [6]float32{10, 12, 7, 14, 15, 9})
	} else {
		for _, x := range []float32{0, 14} {
			parts = append(parts, [6]float32{x, 6, 13, x + 2, 15, 15},
				[6]float32{x, 6, 9, x + 2, 9, 13}, [6]float32{x, 12, 9, x + 2, 15, 13})
		}
	}
	facing, _ := props["minecraft:cardinal_direction"].(string)
	out := make([]shape.Box, len(parts))
	for i, p := range parts {
		x0, y0, z0, x1, y1, z1 := p[0], p[1]-drop, p[2], p[3], p[4]-drop, p[5]
		switch facing {
		case "north":
			z0, z1 = 16-z1, 16-z0
		case "east":
			x0, z0, x1, z1 = z0, x0, z1, x1
		case "west":
			x0, z0, x1, z1 = 16-z1, x0, 16-z0, x1
		}
		out[i] = px(x0, y0, z0, x1, y1, z1)
	}
	return out
}

// buttonBoxes puts a button on the face it was pressed on; facing_direction is
// the way it sticks out.
func buttonBoxes(props map[string]any) []shape.Box {
	deep := float32(2)
	if stateInt(props, "button_pressed_bit") != 0 {
		deep = 1
	}
	switch stateInt(props, "facing_direction") {
	case 0:
		return []shape.Box{px(5, 16-deep, 6, 11, 16, 10)}
	case 2:
		return []shape.Box{px(5, 6, 16-deep, 11, 10, 16)}
	case 3:
		return []shape.Box{px(5, 6, 0, 11, 10, deep)}
	case 4:
		return []shape.Box{px(16-deep, 6, 5, 16, 10, 11)}
	case 5:
		return []shape.Box{px(0, 6, 5, deep, 10, 11)}
	}
	return []shape.Box{px(5, 0, 6, 11, deep, 10)}
}
