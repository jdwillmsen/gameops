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

func TestNoLeapFromOrOntoABlockThatSpoilsIt(t *testing.T) {
	from, to := protocol.BlockPos{4, 4, 2}, protocol.BlockPos{4, 4, 4}
	// Steps up to the takeoff, so that only the block can rule the leap out.
	stepped := func() world {
		w := ledges()
		w[protocol.BlockPos{5, 1, 1}] = "dirt"
		w[protocol.BlockPos{5, 1, 2}], w[protocol.BlockPos{5, 2, 2}] = "dirt", "dirt"
		return w
	}
	if plan, err := Find(stepped(), from, to, 0); err != nil || len(plan) != 1 {
		t.Fatalf("unspoiled: plan %v, err %v", plan, err)
	}
	for _, name := range []string{"honey_block", "soul_sand", "farmland", "slime", "ice", "packed_ice", "web"} {
		for _, z := range []int32{2, 4} {
			w := stepped()
			y := int32(3)
			if name == "web" {
				y = 4
			}
			w[protocol.BlockPos{4, y, z}] = name
			if plan, err := Find(w, from, to, 0); err == nil {
				t.Errorf("%s at z %d: planned %v", name, z, plan)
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
