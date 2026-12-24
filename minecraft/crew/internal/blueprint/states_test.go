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
