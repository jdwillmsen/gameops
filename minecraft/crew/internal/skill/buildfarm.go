package skill

import (
	"maps"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// sow plants a crop: a click on top of the farmland under it. It does not come
// from the placement table, which has no entry for every stem.
var sow = place.Recipe{Support: "bottom", Face: "top", Hit: [3]float32{0.5, 1, 0.5}, Soil: "farmland"}

// creativeOnly says the block takes creative mode to lay: farmland is tilled
// rather than carried, and a crop has to have it.
func (b *Build) creativeOnly(block string) bool {
	return !b.self().Creative && (block == "farmland" || blueprint.Crop(block))
}

// fruited says the block found where farmland is planned is the dirt a stem's
// fruit leaves under itself. That is the farm working, and farmland laid there
// again would not last.
func (b *Build) fruited(c BuildCell, found string) bool {
	if c.Block != "farmland" || found != "dirt" {
		return false
	}
	over, known := b.world.Block(protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()})
	return known && (over == "pumpkin" || over == "melon_block")
}

// tend notes which count a farmland or crop cell went into, so that one which
// no longer holds can be taken out of it again.
func (b *Build) tend(i int, count *int) {
	if block := b.spec.Cells[i].Block; block != "farmland" && !blueprint.Crop(block) {
		return
	}
	if b.tended == nil {
		b.tended = map[int]*int{}
	}
	b.tended[i] = count
}

// lost takes the beds and crops that no longer hold out of the counts, and
// returns the ones to lay again: dry farmland turns back to dirt, and a fall
// tramples bed and crop. What this unit cannot lay is left as it is, and so is
// a cell already laid again maxClears times; both are counted as skipped.
func (b *Build) lost() []int {
	var out []int
	for _, i := range slices.Sorted(maps.Keys(b.tended)) {
		c := b.spec.Cells[i]
		if _, known := b.world.Block(c.Pos); !known || b.matches(c) {
			continue
		}
		*b.tended[i]--
		delete(b.tended, i)
		if b.creativeOnly(c.Block) || b.relaid[i] >= maxClears {
			bump(&b.rep.SkippedState, c.Block)
			continue
		}
		if b.relaid == nil {
			b.relaid = map[int]int{}
		}
		b.relaid[i]++
		out = append(out, i)
	}
	return out
}

// unsoiled says a crop's cell has no farmland under it.
func (b *Build) unsoiled(c BuildCell) bool {
	name, known := b.world.Block(protocol.BlockPos{c.Pos.X(), c.Pos.Y() - 1, c.Pos.Z()})
	return known && name != "farmland"
}
