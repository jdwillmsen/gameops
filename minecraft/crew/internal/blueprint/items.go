package blueprint

// blockItems names the item that places a block where the two differ. The
// game's commands refuse the block's name for every one of these, and a chest
// can only ever hold the item.
var blockItems = map[string]string{
	"carrots":              "carrot",
	"melon_stem":           "melon_seeds",
	"pumpkin_stem":         "pumpkin_seeds",
	"redstone_wire":        "redstone",
	"unpowered_comparator": "comparator",
	"unpowered_repeater":   "repeater",
	"wheat":                "wheat_seeds",
}

// Item is the name of the item a unit holds to place the block.
func Item(block string) string {
	if item, ok := blockItems[block]; ok {
		return item
	}
	return block
}
