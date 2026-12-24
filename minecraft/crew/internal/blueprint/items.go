package blueprint

import (
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// unlisted names the items for blocks the calibration never placed.
var unlisted = map[string]string{
	"pumpkin_stem":  "pumpkin_seeds",
	"redstone_wire": "redstone",
	"reeds":         "sugar_cane",
	"water":         "water_bucket",
}

// Item is the name of the item that places the block, which is what a chest
// holds: the calibration table's where it has the block.
func Item(block string) string {
	if t, err := place.Default(); err == nil {
		if b := t.Blocks[block]; b != nil && b.Item != "" {
			return strings.TrimPrefix(b.Item, "minecraft:")
		}
	}
	if item, ok := unlisted[block]; ok {
		return item
	}
	return block
}

// Unplaceable says no single click on a dry site places the block: water comes
// from a bucket, and sugar cane stands only beside water.
func Unplaceable(block string) bool { return block == "water" || block == "reeds" }
