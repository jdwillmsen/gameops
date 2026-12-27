package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var tillPlot = Area{Min: protocol.BlockPos{4, 1, 4}, Max: protocol.BlockPos{6, 1, 6}}

// newTillPlot is a flat grass plot and a chest holding what is given.
func newTillPlot(t *testing.T, stock ...slotStack) *tillSite {
	t.Helper()
	s := newTillSite(t, "wheat_field", 0)
	s.w.fill("air", 0, 1, 0, 21, 6, 21)
	s.w.fill("grass_block", 0, 0, 0, 21, 0, 21)
	s.w[tillChest] = "chest"
	s.cells = nil
	for x := tillPlot.Min.X(); x <= tillPlot.Max.X(); x++ {
		for z := tillPlot.Min.Z(); z <= tillPlot.Max.Z(); z++ {
			s.cells = append(s.cells, BuildCell{Pos: protocol.BlockPos{x, 1, z}, Block: "wheat"})
		}
	}
	*s.r.chestFor(tillChest) = [27]slotStack{}
	copy(s.r.chestFor(tillChest)[:], stock)
	return s
}

func (s *tillSite) till(t *testing.T) string {
	t.Helper()
	sk := NewTill(s.cw, s.r.self, tillPlot, "wheat", tillChest, WithScaffold(record(t)))
	if st, err := s.r.run(sk, 120000); st != Done || err != nil {
		t.Fatalf("%v, %v, %s", st, err, resultText(sk))
	}
	return resultText(sk)
}

func resultText(sk Skill) string {
	text, _ := sk.(Reporter).Report()
	return text
}

func (s *tillSite) planted(t *testing.T) int {
	t.Helper()
	n := 0
	for _, c := range s.cells {
		if s.w[c.Pos] == "wheat" && s.w[below(c.Pos)] == "farmland" {
			n++
		}
	}
	return n
}

func TestTillPlantsABarePlot(t *testing.T) {
	s := newTillPlot(t, slotStack{idHoe, 1, 600}, slotStack{idWheatSeeds, 9, 601})
	s.w[protocol.BlockPos{5, 1, 5}] = "short_grass"
	if got := s.till(t); s.planted(t) != 9 || got != "planted 9 of 9" {
		t.Fatalf("planted %d: %s", s.planted(t), got)
	}
	if got := s.till(t); got != "planted 9 of 9" {
		t.Fatalf("run again: %s", got)
	}
}

func TestTillNamesTheCellsItLeftAndBreaksNothing(t *testing.T) {
	s := newTillPlot(t, slotStack{idHoe, 1, 600}, slotStack{idWheatSeeds, 9, 601})
	stone, log := protocol.BlockPos{4, 0, 4}, protocol.BlockPos{6, 1, 6}
	s.w[stone], s.w[log] = "stone", "oak_log"
	water := protocol.BlockPos{5, 0, 5}
	s.w[water] = "water"
	got := s.till(t)
	if s.planted(t) != 6 || s.w[stone] != "stone" || s.w[log] != "oak_log" || s.w[water] != "water" {
		t.Fatalf("planted %d: %s", s.planted(t), got)
	}
	for _, want := range []string{"planted 6 of 8", "4,1,4 (stone is not soil)", "6,1,6 (oak_log is in the way)"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
}

func TestTillFindsTheBedUnderGrassAndCropsInATallArea(t *testing.T) {
	s := newTillPlot(t, slotStack{idHoe, 1, 600}, slotStack{idWheatSeeds, 9, 601})
	s.w[protocol.BlockPos{5, 1, 5}] = "short_grass"
	tall := Area{Min: tillPlot.Min, Max: protocol.BlockPos{6, 2, 6}}
	for range 2 {
		sk := NewTill(s.cw, s.r.self, tall, "wheat", tillChest, WithScaffold(record(t)))
		if st, err := s.r.run(sk, 120000); st != Done || err != nil || resultText(sk) != "planted 9 of 9" {
			t.Fatalf("%v, %v, %s", st, err, resultText(sk))
		}
	}
}

// onceCarrying runs do on the first step at which the unit carries item.
type onceCarrying struct {
	Skill
	have func() bool
	do   func()
}

func (o *onceCarrying) Step(ctx context.Context, a Actuator) (Status, error) {
	if o.do != nil && o.have() {
		o.do()
		o.do = nil
	}
	return o.Skill.Step(ctx, a)
}

func TestTillKeepsWhatIsPutDownDuringTheRun(t *testing.T) {
	s := newTillPlot(t, slotStack{idHoe, 1, 600}, slotStack{idWheatSeeds, 9, 601})
	crop, bed, other := protocol.BlockPos{6, 1, 6}, protocol.BlockPos{4, 0, 6}, protocol.BlockPos{5, 1, 6}
	sk := NewTill(s.cw, s.r.self, tillPlot, "wheat", tillChest, WithScaffold(record(t)))
	o := &onceCarrying{Skill: sk, have: func() bool { return s.r.have("wheat_seeds") > 0 }, do: func() {
		s.w[crop], s.w[bed] = "chest", "oak_planks"
		s.w[below(other)], s.w[other] = "farmland", "carrots"
	}}
	st, err := s.r.run(o, 120000)
	if o.do != nil {
		t.Fatal("the unit never fetched seeds")
	}
	if st != Done || err != nil || s.w[crop] != "chest" || s.w[bed] != "oak_planks" || s.w[other] != "carrots" || s.planted(t) != 6 {
		t.Fatalf("%v, %v, %q, %q, %q, planted %d: %s", st, err, s.w[crop], s.w[bed], s.w[other], s.planted(t), resultText(sk))
	}
}

func TestTillHoesInPlaceInCreative(t *testing.T) {
	s := newFarmSite(t, nil)
	water := protocol.BlockPos{5, 0, 5}
	s.w[water] = "water"
	beds := 0
	opened := false
	s.r.onTick = func() {
		for x := tillPlot.Min.X(); x <= tillPlot.Max.X(); x++ {
			for z := tillPlot.Min.Z(); z <= tillPlot.Max.Z(); z++ {
				opened = opened || s.w[protocol.BlockPos{x, 0, z}] == "air"
			}
		}
	}
	sk := NewTill(s.cw, s.r.self, tillPlot, "wheat", tillChest, WithScaffold(record(t)))
	st, err := s.r.run(sk, 60000)
	for x := tillPlot.Min.X(); x <= tillPlot.Max.X(); x++ {
		for z := tillPlot.Min.Z(); z <= tillPlot.Max.Z(); z++ {
			if s.w[protocol.BlockPos{x, 0, z}] == "farmland" && s.w[protocol.BlockPos{x, 1, z}] == "wheat" {
				beds++
			}
		}
	}
	if st != Done || err != nil || opened || beds != 8 || s.w[water] != "water" {
		t.Fatalf("%v, %v, opened %v, planted %d: %s", st, err, opened, beds, resultText(sk))
	}
}

func TestTillSaysWhatTheChestLacks(t *testing.T) {
	s := newTillPlot(t, slotStack{idWheatSeeds, 9, 601})
	got := s.till(t)
	for _, want := range []string{"planted 0 of 9", "4,1,4 (not tilled)", "and 3 more", "lacking wooden_hoe"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	if s.w.count("farmland") != 0 {
		t.Error("tilled without a hoe")
	}
}
