package skill

import (
	"errors"
	"fmt"
	"strings"
	"testing"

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
	names := map[rune]string{'#': "oak_fence", 'f': "farmland", 'w': "water", 'o': "composter", 'c': "chest", 's': "stone", 'h': "oak_slab", 'T': "stone"}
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
			case 'T':
				f.w.put(p.X(), 2, p.Z(), "stone", nil)
			case 'c':
				chest = p
			}
		}
	}
	for p, name := range f.w.simWorld {
		if name == "oak_fence" {
			f.w.props[p] = f.w.fenceArms(p)
		}
	}
	feet := feetAt(float32(at.X()), float32(at.Y()), float32(at.Z()))
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(itemTable)
	return f, chest
}

// fenceArms are the states a server gives a fence, which joins the fences and
// full blocks beside it.
func (w statedWorld) fenceArms(p protocol.BlockPos) map[string]any {
	arms := map[string]any{}
	for side, d := range map[string][2]int32{"north": {0, -1}, "south": {0, 1}, "west": {-1, 0}, "east": {1, 0}} {
		beside := w.simWorld[protocol.BlockPos{p.X() + d[0], p.Y(), p.Z() + d[1]}]
		arms["minecraft:connection_"+side] = beside == "oak_fence" || beside == "stone"
	}
	return arms
}

// Fields with blocks left lying about, which a random search found the unit
// failing on.
func TestFarmHarvestsARaisedFieldAmongLooseBlocks(t *testing.T) {
	for name, layer := range map[string][]string{
		"a fence top beside a stone to slip off": {
			".........", ".........", "..fffff..", ".#fffff.s", "..ffwff.s", "..fffff##", "..fffffs.", "..s....c.", ".......s.",
		},
		"a fence top the walk round a pit goes over": {
			".........", ".........", "..fffff..", "..fffff..", "..ffwff..", "..fffff..", "..fffff..", ".#.s.o.c.", ".#sT.....",
		},
		"a fence top the unit hops at for ever": {
			".h.......", "#....#...", ".sfffff..", "..fffffo.", "..ffwff..", "..fffff..", "..fffff..", ".......c.", ".........",
		},
		"a composter behind a slab": {
			".........", ".........", "..fffff..", "..fffff..", "..ffwff..", "..fffff..", "ohfffff..", ".......c.", ".........",
		},
		"a composter whose only way out is a fence top": {
			".#o#.....", "..hh.s.h#", "..fffff..", "#.fffff..", "o.ffwffo.", ".#fffff..", "..fffff##", "..oo...c.", "...#..h..",
		},
	} {
		for _, turned := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, turned %v", name, turned), func(t *testing.T) {
				f, chest := raisedSim(t, protocol.BlockPos{3, 1, 10}, layer, turned)
				f.r.give(0, idWheatSeeds, 64)
				s := NewFarm(f.w, f.r.self, raisedBeds, "")
				if err := s.Ready(f.r.self()); err != nil {
					t.Fatal(err)
				}
				if st, err := f.r.run(s, 5000); st != Done || err != nil || report(s) != "harvested 24, replanted 24" {
					t.Fatalf("status %v, err %v, report %q, want all 24 crops harvested and replanted", st, err, report(s))
				}
				if st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, s), 1000); st != Done || err != nil {
					t.Fatalf("storing: status %v, err %v", st, err)
				}
			})
		}
	}
}

// The short way over a fence top is one the unit slipped off, and then tried
// until the visit was given up.
func TestFarmStoreGoesRoundAFenceTop(t *testing.T) {
	f, chest := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{
		"...s.ssfs", ".f#sof.s.", "s#f#.#...", ".s.s#ss..", "o#f.ff.f.", "..#..o.##", "..o..s#s#", ".f..ffff#", ".#.ofscs.",
	}, false)
	f.r.give(0, idWheat, 20)
	if st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, nil), 1000); st != Done || err != nil || f.r.have("wheat") != 0 {
		t.Fatalf("status %v, err %v, %d wheat carried, want it stored", st, err, f.r.have("wheat"))
	}
}

func (f *farmSim) farmland() int { return f.w.count("farmland") }

func TestFarmHarvestsEveryCropOfAFarmPlot(t *testing.T) {
	for _, turned := range []bool{false, true} {
		t.Run(fmt.Sprintf("turned %v", turned), func(t *testing.T) {
			f, chest := raisedSim(t, protocol.BlockPos{3, 1, 10}, farmPlotSoil, turned)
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
			if st, err = f.r.run(NewFarmStore(f.w, f.r.self, chest, s), 1000); st != Done || err != nil {
				t.Fatalf("storing: status %v, err %v", st, err)
			}
			if f.r.have("wheat") != 0 || f.r.jumps != 0 {
				t.Fatalf("%d wheat still carried, %d jumps, want all of it stored without a jump", f.r.have("wheat"), f.r.jumps)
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

// The storing step comes last, so its report is the one a farm task keeps.
func TestAFarmTasksResultSaysWhichRipeCropsItLeft(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
	}, false)
	chest := protocol.BlockPos{3, 1, 3}
	f.w.put(3, 1, 3, "chest", nil)
	f.r.give(0, idWheatSeeds, 64)
	f.r.give(1, idWheatSeeds, 64)
	farm := NewFarm(f.w, f.r.self, Area{Min: protocol.BlockPos{6, 2, 6}, Max: protocol.BlockPos{16, 2, 16}}, "")
	store := NewFarmStore(f.w, f.r.self, chest, farm)
	for _, s := range []Skill{farm, store} {
		if err := s.Ready(f.r.self()); err != nil {
			t.Fatal(err)
		}
		if st, err := f.r.run(s, 40000); st != Done || err != nil {
			t.Fatalf("%s: status %v, err %v, want the harvest cut and stored", s.Name(), st, err)
		}
	}
	cut := len(f.r.cleared)
	if cut == 0 || cut == 121 {
		t.Fatalf("broke %d of 121, want the middle of the field out of reach", cut)
	}
	got := report(store)
	want := fmt.Sprintf("harvested %d, replanted %d; left %d ripe (cannot reach crop without trampling farmland) at ", cut, cut, 121-cut)
	if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, fmt.Sprintf(" and %d more", 121-cut-farmNamed)) {
		t.Errorf("result = %q, want it to count and name the %d crops left ripe, and why", got, 121-cut)
	}
	if f.r.have("wheat") != 0 || f.r.jumps != 0 || f.farmland() != 121 {
		t.Errorf("%d wheat carried, %d jumps, %d beds left, want it stored without a jump and every bed whole", f.r.have("wheat"), f.r.jumps, f.farmland())
	}
}

// The controller is sent the first 400 bytes of a result.
func TestAFarmReportFitsWhatIsSent(t *testing.T) {
	f := NewFarm(nil, nil, Area{Min: protocol.BlockPos{-499, -60, -499}, Max: protocol.BlockPos{-436, -60, -436}}, "").(*Farm)
	f.cells = f.plotCells()
	for i, c := range f.cells {
		f.missed[c] = errFarmNoTrample
		if i%2 == 0 {
			f.missed[c] = errors.New("no progress after 3 replans")
		}
	}
	f.harvest, f.planted, f.left = 4096, 4096, 4096
	if got := report(f); len(got) > 400 || !strings.Contains(got, "left 4096 ripe") || !strings.HasSuffix(got, " and 4090 more") {
		t.Errorf("%d bytes: %q", len(got), got)
	}
}

// A walk planned over the raised beds stops below them at a jump the unit will
// not make, and the visit went on trying for minutes.
func TestFarmStoreReachesTheChestFromEverySideOfAFarmPlot(t *testing.T) {
	for _, turned := range []bool{false, true} {
		for x := int32(7); x <= 13; x++ {
			for z := int32(7); z <= 13; z++ {
				at := protocol.BlockPos{x, 1, z}
				f, chest := raisedSim(t, at, farmPlotSoil, turned)
				if f.w.simWorld[at] != "air" {
					continue
				}
				f.r.give(0, idWheat, 20)
				st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, nil), 200)
				if st != Done || err != nil || f.r.have("wheat") != 0 || f.r.jumps != 0 {
					t.Errorf("turned %v from %v: status %v, err %v, %d wheat carried, %d jumps, want it stored in ten seconds", turned, at, st, err, f.r.have("wheat"), f.r.jumps)
				}
			}
		}
	}
}

// The beds at the low side of a level field are ones the unit could not get
// back onto, but it can be standing on one when the harvest ends.
func TestFarmStoreLeavesALevelFieldFromAnyBed(t *testing.T) {
	for x := int32(6); x <= 10; x++ {
		for z := int32(6); z <= 10; z++ {
			f, _ := raisedSim(t, protocol.BlockPos{x, 1, z}, []string{
				"fffffsssss", "fffffsssss", "fffffsssss", "fffffsssss", "fffffsssss",
			}, false)
			for c := range f.w.simWorld {
				if f.w.simWorld[c] == "wheat" {
					f.w.put(c.X(), c.Y(), c.Z(), "air", nil)
				}
			}
			chest := protocol.BlockPos{14, 2, 8}
			f.w.put(14, 2, 8, "chest", nil)
			f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(float32(x), 1.9375, float32(z)), OnGround: true}, path.NewSolid(f.w))
			f.r.Actuator.ItemNames(itemTable)
			f.r.give(0, idWheat, 20)
			st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, nil), 400)
			if st != Done || err != nil || f.r.have("wheat") != 0 || f.farmland() != 25 {
				t.Errorf("from %d,%d: status %v, err %v, %d wheat carried, %d beds left", x, z, st, err, f.r.have("wheat"), f.farmland())
			}
		}
	}
}

// A walk off the field along a causeway: the drops beside it are ones a jump
// back up from would trample the soil, but the walk itself takes no jump.
func TestFarmStoreWalksALevelWayPastADrop(t *testing.T) {
	for name, layer := range map[string][]string{
		"a walkway along the field": {"fffs", "fffs", "fffs", "fffs", "fffs", "fffc"},
		"a causeway from the field": {"fff....", "fffsssc", "fff...."},
	} {
		t.Run(name, func(t *testing.T) {
			f, chest := raisedSim(t, protocol.BlockPos{7, 2, 7}, layer, false)
			f.r.give(0, idWheat, 20)
			st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, nil), 600)
			if st != Done || err != nil || f.r.have("wheat") != 0 || f.r.jumps != 0 {
				t.Fatalf("status %v, err %v, %d wheat carried, %d jumps, want it stored without a jump", st, err, f.r.have("wheat"), f.r.jumps)
			}
		})
	}
}

// A task area may take in the path round a raised bed, which is still ground
// to work the bed from.
func TestFarmHarvestsARaisedFieldFromAPathInsideTheArea(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, farmPlotSoil, false)
	f.r.give(0, idWheatSeeds, 32)
	s := NewFarm(f.w, f.r.self, Area{Min: protocol.BlockPos{7, 2, 7}, Max: protocol.BlockPos{13, 2, 13}}, "")
	st, err := f.r.run(s, 10000)
	if st != Done || err != nil || report(s) != "harvested 24, replanted 24" {
		t.Fatalf("status %v, err %v, report %q, want all 24 crops harvested and replanted", st, err, report(s))
	}
	if f.r.jumps != 0 || f.farmland() != 24 {
		t.Fatalf("%d jumps, %d beds left, want no jump and every bed whole", f.r.jumps, f.farmland())
	}
}

func TestHoplessRulesOutTheJumpOntoABedAndNotTheStepUp(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{"...", ".f.", ".f."}, false)
	h := hopless{Blocks: f.w}
	bed, beside := protocol.BlockPos{7, 2, 7}, protocol.BlockPos{8, 1, 7}
	if _, err := path.Find(f.w, beside, bed, 0); err != nil {
		t.Fatalf("onto the bed with no veto: %v, want the jump planned", err)
	}
	if plan, err := path.Find(h, beside, bed, 0); !errors.Is(err, path.ErrNoPath) {
		t.Errorf("onto the bed: plan %v, err %v, want no way", plan, err)
	}
	f.w.put(6, 1, 7, "stone_slab", nil)
	if _, err := path.Find(h, beside, bed, 0); err != nil {
		t.Errorf("onto the bed by way of a slab: %v", err)
	}
	if _, known := h.BlockHash(protocol.BlockPos{7, 0, 7}); !known {
		t.Error("no hash for a block of the world behind it")
	}
}

// A block beside a composter is a way up to its rim, and a unit that dropped in
// beside a bed would never jump out. The same goes for a gap that a bed and the
// blocks beside it shut in.
func TestFarmStaysOutOfAPitBesideABed(t *testing.T) {
	for name, layer := range map[string][]string{
		"a composter": {
			".........", ".........", "..fffff..", "..fffffos", "..ffwff..", "..fffff..", "..fffff..", ".......c.", ".........",
		},
		"a gap between blocks": {
			".#.....#.", ".........", "..fffff..", ".#fffff..", "..ffwff..", "..fffff..", "..fffff..", "...#.s.c.", "....s....",
		},
	} {
		for _, turned := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, turned %v", name, turned), func(t *testing.T) {
				f, chest := raisedSim(t, protocol.BlockPos{3, 1, 10}, layer, turned)
				f.r.give(0, idWheatSeeds, 64)
				s := NewFarm(f.w, f.r.self, raisedBeds, "")
				if err := s.Ready(f.r.self()); err != nil {
					t.Fatal(err)
				}
				if st, err := f.r.run(s, 10000); st != Done || err != nil || len(f.r.cleared) != 24 {
					t.Fatalf("status %v, err %v, cut %d, want all 24", st, err, len(f.r.cleared))
				}
				if st, err := f.r.run(NewFarmStore(f.w, f.r.self, chest, s), 1000); st != Done || err != nil {
					t.Fatalf("storing: status %v, err %v", st, err)
				}
			})
		}
	}
}
