package quirks_test

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/quirks"
)

func TestPagesCoverEveryKindOnValidBlueprints(t *testing.T) {
	pages, err := quirks.Pages()
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, p := range pages {
		for _, c := range p.Cells {
			if !slices.Contains(kinds, c.Kind) {
				kinds = append(kinds, c.Kind)
			}
		}
	}
	for _, want := range []string{"stairs", "slab", "double slab", "log", "door", "trapdoor", "gate", "bed", "ladder", "torch",
		"lever", "button", "repeater", "comparator", "furnace", "chest", "rail", "snow layer", "candle", "sea pickle",
		"carpet", "gravity", "tall plant", "water", "farmland and crop"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("no %s", want)
		}
	}
}

func TestTheQuirksAreNotALibraryBlueprint(t *testing.T) {
	names, err := fs.Glob(blueprints.Files, "*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.HasPrefix(n, "quirks") {
			t.Errorf("%s is in the library", n)
		}
	}
}
