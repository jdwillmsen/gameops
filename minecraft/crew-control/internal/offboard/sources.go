package offboard

import (
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

// HoldingOf is what a poll of the unit says it has on it.
func HoldingOf(l telemetry.Live) Holding {
	known := l.Online && l.Spawned && !l.InventoryUnknown
	return Holding{At: l.At, Known: known,
		Empty: known && len(l.Inventory) == 0 && len(l.Armour) == 0 && l.Offhand == nil}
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
