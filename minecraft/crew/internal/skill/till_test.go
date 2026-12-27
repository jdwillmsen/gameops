package skill

import (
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
