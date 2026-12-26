package offboard

import (
	"fmt"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

// HoldingOf is what a poll of the unit says it has on it.
func HoldingOf(l telemetry.Live) Holding {
	known := l.Online && l.Spawned && !l.InventoryUnknown
	var items []string
	if known {
		for _, it := range l.Inventory {
			items = append(items, fmt.Sprintf("%d %s", it.Count, it.Name))
		}
		for _, it := range l.Armour {
			items = append(items, "worn "+it.Name)
		}
		if l.Offhand != nil {
			items = append(items, "offhand "+l.Offhand.Name)
		}
		if l.GridHeld {
			items = append(items, "items in a crafting grid")
		}
	}
	return Holding{At: l.At, Known: known, Items: strings.Join(items, ", "),
		Empty: known && len(items) == 0, GridUnchecked: known && !l.GridSaid}
}

// ChestsOf is every block of a return place, which is a chest or a row of
// them. The unit passes over a block that is no chest.
func ChestsOf(b ledger.Box) []Chest {
	var out []Chest
	for y := b.Min.Y; y <= b.Max.Y; y++ {
		for x := b.Min.X; x <= b.Max.X; x++ {
			for z := b.Min.Z; z <= b.Max.Z; z++ {
				if len(out) == maxChests {
					return out
				}
				out = append(out, Chest{int(x), int(y), int(z)})
			}
		}
	}
	return out
}
