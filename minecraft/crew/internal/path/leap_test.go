package path

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Two ledges one gap apart, four above the floor at y 0.
func ledges() world {
	w := flat(10)
	for x := int32(0); x < 10; x++ {
		for y := int32(1); y <= 8; y++ {
			for z := int32(0); z < 10; z++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	for y := int32(1); y <= 3; y++ {
		for _, z := range []int32{2, 4} {
			w[protocol.BlockPos{4, y, z}] = "dirt"
		}
	}
	return w
}

func TestALeapIsPlannedOnlyWhereAMissIsHarmless(t *testing.T) {
	from, to := protocol.BlockPos{4, 4, 2}, protocol.BlockPos{4, 4, 4}
	// Ground two below the takeoff under the gap and past the landing: a
	// harmless miss, and too deep to climb out of.
	safe := func() world {
		w := ledges()
		w[protocol.BlockPos{4, 1, 3}] = "dirt"
		w[protocol.BlockPos{4, 1, 5}] = "dirt"
		// Steps back up beside it.
		w[protocol.BlockPos{5, 1, 3}] = "dirt"
		w[protocol.BlockPos{5, 1, 2}], w[protocol.BlockPos{5, 2, 2}] = "dirt", "dirt"
		return w
	}
	plan, err := Find(safe(), from, to, 0)
	if err != nil || len(plan) != 1 {
		t.Fatalf("plan %v, err %v", plan, err)
	}
	for name, spoil := range map[string]func(world){
		"a deep gap":          func(w world) { w[protocol.BlockPos{4, 1, 3}], w[protocol.BlockPos{4, 0, 3}] = "air", "air" },
		"lava in the gap":     func(w world) { w[protocol.BlockPos{4, 1, 3}] = "lava" },
		"magma in the gap":    func(w world) { w[protocol.BlockPos{4, 1, 3}] = "magma" },
		"a deep drop past it": func(w world) { w[protocol.BlockPos{4, 1, 5}], w[protocol.BlockPos{4, 0, 5}] = "air", "air" },
		"a ledge that burns":  func(w world) { w[protocol.BlockPos{4, 3, 4}] = "magma" },
		"water in the gap":    func(w world) { w[protocol.BlockPos{4, 2, 3}] = "water" },
		"a low ceiling":       func(w world) { w[protocol.BlockPos{4, 6, 3}] = "dirt" },
		"a gap two cells wide": func(w world) {
			w[protocol.BlockPos{4, 3, 4}], w[protocol.BlockPos{4, 2, 4}] = "air", "air"
			w[protocol.BlockPos{4, 3, 5}] = "dirt"
		},
	} {
		w := safe()
		spoil(w)
		goal := to
		if name == "a gap two cells wide" {
			goal = protocol.BlockPos{4, 4, 5}
		}
		if plan, err := Find(w, from, goal, 0); err == nil {
			t.Errorf("%s: planned %v", name, plan)
		}
	}
}

// Each case is a leap that only the block can rule out: without it, or with
// stone there, the leap is planned.
func TestNoLeapFromOrOntoABlockThatSpoilsIt(t *testing.T) {
	from := protocol.BlockPos{4, 4, 2}
	// Steps up to the takeoff, so there is a way back from a miss.
	stepped := func() world {
		w := ledges()
		w[protocol.BlockPos{5, 1, 1}] = "dirt"
		w[protocol.BlockPos{5, 1, 2}], w[protocol.BlockPos{5, 2, 2}] = "dirt", "dirt"
		// Ground past the landing, so that one a block up is within reach.
		w[protocol.BlockPos{4, 1, 5}] = "dirt"
		return w
	}
	type spoil struct {
		at, to protocol.BlockPos
	}
	level := protocol.BlockPos{4, 4, 4}
	takeoff := spoil{protocol.BlockPos{4, 3, 2}, level}
	landing := spoil{protocol.BlockPos{4, 3, 4}, level}
	cases := map[string][]spoil{
		"honey_block": {takeoff, landing},
		// Soul sand stands short of a full block, which rules out a level
		// landing on its own, so it is tried one up.
		"soul_sand":  {takeoff, {protocol.BlockPos{4, 4, 4}, protocol.BlockPos{4, 5, 4}}},
		"farmland":   {takeoff, landing},
		"slime":      {takeoff, landing},
		"ice":        {takeoff, landing},
		"packed_ice": {takeoff, landing},
		// A web holds nothing up, so only one beside the takeoff is left to
		// the leap to refuse.
		"web": {{protocol.BlockPos{3, 4, 2}, level}},
	}
	for name, spoils := range cases {
		for _, c := range spoils {
			w := stepped()
			w[c.at] = "stone"
			if plan, err := Find(w, from, c.to, 0); err != nil || len(plan) != 1 {
				t.Fatalf("stone for %s at %v: plan %v, err %v", name, c.at, plan, err)
			}
			w[c.at] = name
			if plan, err := Find(w, from, c.to, 0); err == nil {
				t.Errorf("%s at %v: planned %v", name, c.at, plan)
			}
		}
	}
}

func TestNoLeapOverAHoleWithNoWayOut(t *testing.T) {
	// Walls beside the gap leave a slot under it.
	w := ledges()
	for y := int32(1); y <= 3; y++ {
		for z := int32(0); z < 10; z++ {
			w[protocol.BlockPos{3, y, z}], w[protocol.BlockPos{5, y, z}] = "dirt", "dirt"
		}
	}
	w[protocol.BlockPos{4, 1, 3}] = "dirt"
	if plan, err := Find(w, protocol.BlockPos{4, 4, 2}, protocol.BlockPos{4, 4, 4}, 0); err == nil && len(plan) == 1 {
		t.Errorf("planned %v", plan)
	}
}
