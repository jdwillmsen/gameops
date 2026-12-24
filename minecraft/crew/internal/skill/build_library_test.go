package skill

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

// The hut, wall and farm plot are the builds a unit is given first, so every
// cell must be one a click can produce: none may end up skipped.
func TestStarterBuildsAreWhollyPlaceableByAUnit(t *testing.T) {
	for _, name := range []string{"starter_hut", "wall_gate", "farm_plot"} {
		bp, err := blueprint.LoadFS(blueprints.Files, name+".json")
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]bool{}
		for _, c := range BlueprintCells(bp, [3]int32{0, 64, 0}, 0) {
			kinds[c.Block] = true
			if blueprint.ClickDerivable(c.States) {
				continue
			}
			if _, ok := tableRecipe(c); !ok {
				t.Errorf("%s: %s %v cannot be placed by a click", name, c.Block, c.States)
			}
		}
		if len(kinds) > hotbarSlots {
			t.Errorf("%s: %d kinds of block, more than a hotbar holds", name, len(kinds))
		}
	}
}
