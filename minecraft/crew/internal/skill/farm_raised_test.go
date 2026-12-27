package skill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// farmPlotSoil is the layer the farm_plot blueprint lays on the ground, with
// its middle bed as the water a farm needs: a fence with one way in, a path
// round the beds, and a composter and a chest at two corners of them.
var farmPlotSoil = []string{
	"####.####",
	"#.......#",
	"#.fffff.#",
	"#.fffff.#",
	"#.ffwff.#",
	"#.fffff.#",
	"#.fffff.#",
	"#o.....c#",
	"#########",
}

// raisedBeds is the plot of farmPlotSoil laid from (6, 1, 6): 24 beds.
var raisedBeds = Area{Min: protocol.BlockPos{8, 2, 8}, Max: protocol.BlockPos{12, 2, 12}}

// raisedSim is a farmSim on bare ground, with a layer laid on it from
// (6, 1, 6), ripe wheat on every bed, and the unit in the cell at.
func raisedSim(t *testing.T, at protocol.BlockPos, layer []string, turned bool) (f *farmSim, chest protocol.BlockPos) {
	t.Helper()
	f = newFarmSim(t)
	for x := int32(0); x < 24; x++ {
		for z := int32(0); z < 24; z++ {
			f.w.put(x, 0, z, "dirt", nil)
		}
	}
	names := map[rune]string{'#': "oak_fence", 'f': "farmland", 'w': "water", 'o': "composter", 'c': "chest", 's': "stone"}
	for r, row := range layer {
		for c, ch := range row {
			p := protocol.BlockPos{6 + int32(c), 1, 6 + int32(r)}
			if turned {
				p = protocol.BlockPos{p.Z(), 1, p.X()}
			}
			if ch == '.' {
				continue
			}
			f.w.put(p.X(), 1, p.Z(), names[ch], nil)
			switch ch {
			case 'f':
				f.w.put(p.X(), 2, p.Z(), "wheat", map[string]any{"growth": int32(7)})
			case 'c':
				chest = p
			}
		}
	}
	feet := feetAt(float32(at.X()), float32(at.Y()), float32(at.Z()))
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(itemTable)
	return f, chest
}

func (f *farmSim) farmland() int { return f.w.count("farmland") }

func TestFarmHarvestsEveryCropOfAFarmPlot(t *testing.T) {
	for _, turned := range []bool{false, true} {
		t.Run(fmt.Sprintf("turned %v", turned), func(t *testing.T) {
			f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, farmPlotSoil, turned)
			f.r.give(0, idWheatSeeds, 32)
			s := NewFarm(f.w, f.r.self, raisedBeds, "")
			if err := s.Ready(f.r.self()); err != nil {
				t.Fatal(err)
			}
			st, err := f.r.run(s, 10000)
			if st != Done || err != nil || report(s) != "harvested 24, replanted 24" {
				t.Fatalf("status %v, err %v, report %q, want all 24 crops harvested and replanted", st, err, report(s))
			}
			if len(f.r.cleared) != 24 || len(f.sown) != 24 || f.farmland() != 24 {
				t.Fatalf("broke %d, sowed %d, %d beds left", len(f.r.cleared), len(f.sown), f.farmland())
			}
			if f.r.jumps != 0 {
				t.Fatalf("jumped %d times on a farm", f.r.jumps)
			}
		})
	}
}

func TestFarmHarvestsARaisedFieldWithBlocksBesideIt(t *testing.T) {
	for name, layer := range map[string][]string{
		"a block at the far side": {
			".........", ".........", "..fffff..", "..fffff..", "..ffwffs.", "..fffff..", "..fffff..",
		},
		"a block at each corner": {
			".........", ".s.....s.", "..fffff..", "..fffff..", "..ffwff..", "..fffff..", "..fffff..", ".s.....s.",
		},
		"a path cut off behind it": {
			".........", ".........", "..fffff..", "..fffff..", "..ffwff..", "..fffff..", "..fffff..", ".#.....#.", ".#######.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, layer, false)
			f.r.give(0, idWheatSeeds, 32)
			s := NewFarm(f.w, f.r.self, raisedBeds, "")
			if err := s.Ready(f.r.self()); err != nil {
				t.Fatal(err)
			}
			st, err := f.r.run(s, 10000)
			if st != Done || err != nil || report(s) != "harvested 24, replanted 24" {
				t.Fatalf("status %v, err %v, report %q, want all 24 crops harvested and replanted", st, err, report(s))
			}
			if f.r.jumps != 0 || f.farmland() != 24 {
				t.Fatalf("%d jumps, %d beds left, want no jump and every bed whole", f.r.jumps, f.farmland())
			}
		})
	}
}

func TestFarmNamesTheRipeCropsItLeft(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
	}, false)
	f.r.give(0, idWheatSeeds, 64)
	f.r.give(1, idWheatSeeds, 64)
	s := NewFarm(f.w, f.r.self, Area{Min: protocol.BlockPos{6, 2, 6}, Max: protocol.BlockPos{16, 2, 16}}, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 40000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, want the harvest kept", st, err)
	}
	cut := len(f.r.cleared)
	if cut == 0 || cut == 121 {
		t.Fatalf("broke %d of 121, want the middle of the field out of reach", cut)
	}
	got := report(s)
	want := fmt.Sprintf("harvested %d, replanted %d; left ripe ", cut, cut)
	if !strings.HasPrefix(got, want) || !strings.Contains(got, "cannot reach crop without trampling farmland") ||
		!strings.HasSuffix(got, fmt.Sprintf(" and %d more", 121-cut-farmNamed)) {
		t.Errorf("report = %q, want it to name the %d crops left ripe, and why", got, 121-cut)
	}
	if f.r.jumps != 0 || f.farmland() != 121 {
		t.Errorf("%d jumps, %d beds left, want no jump and every bed whole", f.r.jumps, f.farmland())
	}
}

func TestHoplessKeepsAStepUpAsAFloor(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{"...", ".f.", ".f."}, false)
	f.w.put(6, 1, 7, "stone_slab", nil)
	h := hopless{Blocks: f.w, feet: func() mgl32.Vec3 { return f.r.Pose().Feet }}
	for c, want := range map[protocol.BlockPos]string{
		{7, 1, 7}: "water",      // a raised bed
		{6, 1, 7}: "stone_slab", // low enough to step onto
		{7, 0, 7}: "dirt",
		{6, 0, 8}: "dirt",
	} {
		if got, _ := h.Block(c); got != want {
			t.Errorf("%v = %q, want %q", c, got, want)
		}
	}
}
