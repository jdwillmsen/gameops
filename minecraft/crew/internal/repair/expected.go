package repair

import (
	"maps"
	"strings"
)

// Kinds of cell that differ from the plan in normal use and are left alone.
const (
	ExpectedPistonHead = "extended piston head"
	ExpectedFurnaceOut = "furnace gone out"
)

// ExpectedReasons is the whole list of what may differ without being damage.
var ExpectedReasons = map[string]string{
	ExpectedPistonHead: "a powered secret-door piston holds its head in the cell the plan leaves as air; filling it breaks the piston",
	ExpectedFurnaceOut: "the game puts out a lit furnace that has nothing to smelt",
}

// pistonReach is the cell offset a piston's head takes for each
// facing_direction.
var pistonReach = map[string][3]int{"2": {0, 0, 1}, "3": {0, 0, -1}, "4": {1, 0, 0}, "5": {-1, 0, 0}}

const pistonHead = "sticky_piston_arm_collision"

// expectedKind names the listed reason a scanned cell may differ from the
// plan, or "" when it is damage.
func (d *Damage) expectedKind(want *Grid, x, y, z int, wn, gn string) string {
	wname, wstates := splitBlock(wn)
	gname, gstates := splitBlock(gn)
	switch {
	case IsAir(wn) && gname == pistonHead:
		facing := gstates["facing_direction"]
		off, ok := pistonReach[facing]
		if !ok {
			return ""
		}
		bx, by, bz := x-off[0], y-off[1], z-off[2]
		if !inBox(want.Box, bx, by, bz) {
			return ""
		}
		base, states := splitBlock(d.palette.Name(want.At(bx, by, bz)))
		if base == "sticky_piston" && states["facing_direction"] == facing {
			return ExpectedPistonHead
		}
	case strings.HasPrefix(wname, "lit_") && aliases[wname] == gname && holds(gstates, wstates):
		return ExpectedFurnaceOut
	}
	return ""
}

// sameBlock reports whether a scanned block is the planned one apart from the
// states that change in use, or is the lit twin of an unlit plan.
func sameBlock(want, got string) bool {
	wname, wstates := splitBlock(want)
	gname, gstates := splitBlock(got)
	return (wname == gname || aliases[gname] == wname) && sameStates(wstates, gstates)
}

// holds reports whether a scanned block has every state the plan names. A
// plan with no unlit twin leaves the scan spelled with all its states.
func holds(got, want map[string]string) bool {
	for k, v := range want {
		if !ignoredStates[k] && got[k] != v {
			return false
		}
	}
	return true
}

func sameStates(a, b map[string]string) bool {
	strip := func(m map[string]string) map[string]string {
		out := maps.Clone(m)
		maps.DeleteFunc(out, func(k, _ string) bool { return ignoredStates[k] })
		return out
	}
	return maps.Equal(strip(a), strip(b))
}
