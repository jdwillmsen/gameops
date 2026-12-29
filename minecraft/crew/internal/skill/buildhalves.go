package skill

import (
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

// secondHalf says the cell is filled by the placement of another: a bed's head,
// or the upper half of a door or a tall plant.
func secondHalf(c BuildCell) bool {
	upper, _ := stateBool(c.States["upper_block_bit"])
	head, _ := stateBool(c.States["head_piece_bit"])
	return twoBlocks(c.Block) && (upper || head)
}

// planHalves keeps the second halves to be judged once the rest stands. One
// with another block in its cell goes to the front, so that it is cleared
// before the placement that needs the room.
func (b *Build) planHalves(i int, c BuildCell, clear *[]int) {
	b.halves = append(b.halves, i)
	if name, known := b.world.Block(c.Pos); known && name != c.Block && !repair.IsAir(name) && !isLiquid(name) {
		*clear = append(*clear, i)
	}
}

// judgeHalves counts what the other halves' placements left behind.
func (b *Build) judgeHalves() {
	for _, i := range b.halves {
		if b.matches(b.spec.Cells[i]) {
			b.rep.Placed++
		} else {
			bump(&b.rep.SkippedState, b.spec.Cells[i].Block)
		}
	}
	b.halves = nil
}

// covered is the cell over a door or a tall plant, when something stands where
// its upper half goes. A blueprint's cells leave that half out, so nothing else
// would clear it.
func (b *Build) covered(c BuildCell) (protocol.BlockPos, string, bool) {
	if !b.self().Creative || !twoBlocks(c.Block) || secondHalf(c) || isRepairBed(c.Block) {
		return protocol.BlockPos{}, "", false
	}
	at := protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}
	name, known := b.world.Block(at)
	if !known || name == c.Block || repair.IsAir(name) || isLiquid(name) ||
		slices.ContainsFunc(b.spec.Cells, func(o BuildCell) bool { return o.Pos == at }) {
		return protocol.BlockPos{}, "", false
	}
	return at, name, true
}
