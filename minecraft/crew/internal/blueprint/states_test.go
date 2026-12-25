package blueprint

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// grown names the states no placement gives: a crop grows into them and
// farmland takes them from water.
var grown = map[string]bool{"growth": true, "moisturized_amount": true}

func TestEveryShippedStateIsOneAPlacementGives(t *testing.T) {
	table, err := place.Default()
	if err != nil {
		t.Fatal(err)
	}
	files, err := blueprints.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, err := blueprints.Files.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		var b Blueprint
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
	palette:
		for _, p := range b.Palette {
			if len(p.States) == 0 || p.States["upper_block_bit"] == true {
				continue
			}
			for k := range p.States {
				if grown[k] {
					continue palette
				}
			}
			for r := 0; r < 360; r += 90 {
				states := RotateStates(p.States, r)
				if _, ok := table.Lookup(p.Name, states); !ok {
					t.Errorf("%s turned %d: no click gives %s %v", f.Name(), r, p.Name, states)
				}
			}
		}
	}
}

func TestChosenLeavesOutWhatTheGameSets(t *testing.T) {
	for block, states := range map[string]map[string]any{
		"farmland": {"moisturized_amount": 7}, "wheat": {"growth": 7}, "carrots": {"growth": 7},
		"potatoes": {"growth": 7}, "beetroot": {"growth": 7}, "pumpkin_stem": {"growth": 7}, "melon_stem": {"growth": 7},
	} {
		if got := Chosen(block, states); len(got) != 0 || len(states) != 1 {
			t.Errorf("%s: %v from %v", block, got, states)
		}
		if Crop(block) != (block != "farmland") {
			t.Errorf("%s: crop %v", block, Crop(block))
		}
	}
	// The same key on another block is the blueprint's to choose.
	if got := Chosen("sweet_berry_bush", map[string]any{"growth": 3}); len(got) != 1 {
		t.Errorf("sweet_berry_bush: %v", got)
	}
	stem := Chosen("melon_stem", map[string]any{"growth": 7, "facing_direction": 2})
	if len(stem) != 1 || stem["facing_direction"] != 2 {
		t.Errorf("melon_stem: %v", stem)
	}
}
