package offboard

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

func TestOnlyAnInventoryTheServerSentCountsEmpty(t *testing.T) {
	in := telemetry.Live{Online: true, Spawned: true}
	if h := HoldingOf(in); !h.Empty {
		t.Fatal("empty unit not empty")
	}
	for name, l := range map[string]telemetry.Live{
		"offline":     {Spawned: true},
		"not spawned": {Online: true},
		"not sent":    {Online: true, Spawned: true, InventoryUnknown: true},
		"offhand":     {Online: true, Spawned: true, Offhand: &telemetry.LiveItem{}},
		"armour":      {Online: true, Spawned: true, Armour: []telemetry.LiveArmour{{}}},
		"inventory":   {Online: true, Spawned: true, Inventory: []telemetry.LiveItem{{}}},
	} {
		if HoldingOf(l).Empty {
			t.Errorf("%s reads empty", name)
		}
	}
}

func TestReturnPlaceChestsAreBounded(t *testing.T) {
	got := ChestsOf(ledger.Box{Min: ledger.Pos{X: 1, Y: 2, Z: 3}, Max: ledger.Pos{X: 20, Y: 2, Z: 3}})
	if len(got) != maxChests || got[0] != (Chest{1, 2, 3}) || got[1] != (Chest{2, 2, 3}) {
		t.Fatalf("chests = %v", got)
	}
}

func TestHoldingNamesWhatTheUnitHas(t *testing.T) {
	got := HoldingOf(telemetry.Live{Online: true, Spawned: true,
		Inventory: []telemetry.LiveItem{{Name: "cobblestone", Count: 5}},
		Armour:    []telemetry.LiveArmour{{Name: "iron_helmet"}},
		Offhand:   &telemetry.LiveItem{Name: "shield"}})
	if want := "5 cobblestone, worn iron_helmet, offhand shield"; got.Items != want {
		t.Errorf("items %q, want %q", got.Items, want)
	}
}

func TestAHeldGridIsNotAnEmptyUnit(t *testing.T) {
	h := HoldingOf(telemetry.Live{Online: true, Spawned: true, GridHeld: true})
	if h.Empty || h.Items != "items in a crafting grid" {
		t.Errorf("empty %v, items %q", h.Empty, h.Items)
	}
}

// A unit that never says is drained like any other, and the operator is told.
func TestAUnitThatDoesNotReportItsGridIsMarkedUnchecked(t *testing.T) {
	h := HoldingOf(telemetry.Live{Online: true, Spawned: true})
	if !h.Empty || !h.GridUnchecked {
		t.Errorf("empty %v, unchecked %v", h.Empty, h.GridUnchecked)
	}
	if h := HoldingOf(telemetry.Live{Online: true, Spawned: true, GridSaid: true}); h.GridUnchecked {
		t.Error("a unit that said its grids are clear is marked unchecked")
	}
}
