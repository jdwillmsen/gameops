package task

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func TestAHarvestTaskFetchesSeedFromItsChest(t *testing.T) {
	tpl := Template{Template: farmTemplate, Area: &Area{Max: Chest{X: 3, Z: 3}}, Chest: Chest{X: 7, Y: 64, Z: -2}}
	skills, err := Expand(tpl, nil, func() belief.Snapshot { return belief.Snapshot{} })
	if err != nil {
		t.Fatal(err)
	}
	chest, ok := skills[0].(*skill.Farm).SeedChest()
	if want := (protocol.BlockPos{7, 64, -2}); !ok || chest != want {
		t.Errorf("seed chest %v, %v, want %v", chest, ok, want)
	}
}
