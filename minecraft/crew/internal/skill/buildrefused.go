package skill

import (
	"errors"
	"fmt"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The server refuses a block for a cell something is standing in without a
// word. What is there is not known, but it is usually an animal, which moves
// on if it is given a while.
const (
	// silentTicks is what one refusal costs: two clicks, each waited out.
	silentTicks = 2 * confirmTicks
	// refusedPause is the wait before a refused cell is asked for again.
	refusedPause = 40
	// cellPatience is what one cell is given in all, about half a minute at 20
	// ticks a second. An animal still there after that is likely penned in, and
	// waiting longer only delays saying so.
	cellPatience = 600
	// buildPatience is what every refused cell of a build may cost together,
	// about five minutes, so that many of them cannot hold it for hours.
	buildPatience = 6000
)

var errBlocked = errors.New("an animal or something else may be standing in the cell")

// refusedCell puts off a cell the server would not fill. The first refusal in
// its turn sends it behind the others; after that, or with no others left, the
// unit waits and asks again until the cell or the build has had its share.
func (b *Build) refusedCell(a Actuator, err error) outcome {
	b.charge(silentTicks)
	b.place, b.nav, b.click, b.settling = nil, nil, clickState{}, 0
	if b.log != nil {
		// The block only: the cell is a lab coordinate.
		b.log.Info("build_cell_refused", map[string]any{"block": b.cell().Block})
	}
	if b.refused[b.cur] >= cellPatience || b.stalled >= buildPatience {
		return outcome{st: Failed, err: fmt.Errorf("placing %s: %w; %w", b.cell().Block, err, errBlocked)}
	}
	switch {
	// Coming back to a cell reached from a pillar would mean another pillar.
	case b.perched():
	case b.early:
		b.putBack()
		b.stage = bsPick
		return next
	case !b.putOff[b.cur] && len(b.queue)+len(b.deferred) > 0:
		if b.putOff == nil {
			b.putOff = map[int]bool{}
		}
		b.putOff[b.cur] = true
		b.deferred = append(b.deferred, b.cur)
		b.stage = bsPick
		return next
	}
	b.charge(refusedPause)
	b.pause, b.stage = refusedPause, bsWait
	return next
}

// unfilled says the cell is as the click found it. A block of another name
// there is not something standing in the way, and waiting would not move it.
func (b *Build) unfilled(at protocol.BlockPos) bool {
	name, known := b.world.Block(at)
	return !known || name == "air" || name == "water" || name == "flowing_water"
}

// charge counts ticks a refusal took against the cell and the build.
func (b *Build) charge(ticks int) {
	if b.refused == nil {
		b.refused = map[int]int{}
	}
	b.refused[b.cur] += ticks
	b.stalled += ticks
}

// waitRefused stands by before a refused cell is read again.
func (b *Build) waitRefused(a Actuator) outcome {
	if b.pause > 0 {
		b.pause--
		return b.stand(a)
	}
	b.stage = bsRead
	return next
}

// leansOnRefused says a refused cell still to come is beside this one, which
// therefore cannot be judged for want of a support yet. Cells held back for
// last are not looked at: they come only once this one is done. Water holds
// nothing up.
func (b *Build) leansOnRefused() bool {
	at := b.cell().Pos
	return slices.ContainsFunc(slices.Concat(b.queue, b.deferred), func(i int) bool {
		c := b.spec.Cells[i]
		apart := abs32(c.Pos.X()-at.X()) + abs32(c.Pos.Y()-at.Y()) + abs32(c.Pos.Z()-at.Z())
		return b.refused[i] > 0 && apart == 1 && c.Block != "water"
	})
}
