package skill

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// The most worn copy of a tool is dug with, so worn ones are used up and do not
// collect on the hotbar.
func TestDiggingUsesTheMostWornCopyOfTheBestTool(t *testing.T) {
	t.Parallel()
	pct := func(n int) *int { return &n }
	s := belief.Snapshot{Inventory: []belief.Item{
		{Slot: 0, Name: "stone_axe", Count: 1},
		{Slot: 1, Name: "wooden_axe", Count: 1, DurabilityPct: pct(2)},
		{Slot: 2, Name: "stone_axe", Count: 1, DurabilityPct: pct(8)},
		{Slot: 20, Name: "stone_axe", Count: 1, DurabilityPct: pct(1)},
		{Slot: 3, Name: "stone_pickaxe", Count: 1},
		{Slot: 4, Name: "stone_pickaxe", Count: 1, DurabilityPct: pct(8)},
	}}
	if got, ok := toolToUseUp(s, "axe"); !ok || got.Slot != 2 {
		t.Errorf("axe slot = %d, %v; want 2", got.Slot, ok)
	}
	if got, _, ok := bestPickaxe(s); !ok || got.Slot != 4 {
		t.Errorf("pickaxe slot = %d, %v; want 4", got.Slot, ok)
	}
}
