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

// judgeHalves counts what the other halves' placements left behind.
func (b *Build) judgeHalves() {
	for _, i := range b.halves {
		if b.matches(b.spec.Cells[i]) {
			b.rep.Placed++
		} else {
			b.skip(b.spec.Cells[i], &b.rep.SkippedState)
		}
	}
	b.halves = nil
}

// otherHalf is where the second half of a two-part block goes.
func otherHalf(c BuildCell) protocol.BlockPos {
	if !isRepairBed(c.Block) {
		return protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}
	}
	direction, _ := stateInt(c.States["direction"])
	off := [4][3]int32{{0, 0, 1}, {-1, 0, 0}, {0, 0, -1}, {1, 0, 0}}[(direction%4+4)%4]
	return protocol.BlockPos{c.Pos.X() + off[0], c.Pos.Y(), c.Pos.Z() + off[2]}
}

// covered is the cell the second half of the current cell goes in, when
// something stands there. It is asked only as the first half is about to be
// placed, so that nothing is broken for a block that never goes in.
func (b *Build) covered(c BuildCell) (protocol.BlockPos, string, bool) {
	var none protocol.BlockPos
	if !b.self().Creative || !twoBlocks(c.Block) || secondHalf(c) {
		return none, "", false
	}
	if r, ok := b.recipes[b.cur]; ok {
		if _, can := clickFor(b.world, c.Block, c.States, r, c.Pos); !can {
			return none, "", false
		}
	}
	at := otherHalf(c)
	name, known := b.world.Block(at)
	if !known || repair.IsAir(name) || isLiquid(name) ||
		slices.ContainsFunc(b.spec.Cells, func(o BuildCell) bool { return o.Pos == at && !(o.Block == c.Block && secondHalf(o)) }) {
		return none, "", false
	}
	return at, name, true
}
