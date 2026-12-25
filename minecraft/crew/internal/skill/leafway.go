package skill

import (
	"errors"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// maxLeafBreaks bounds what one drop is worth: the way through a small oak is
// a few leaves, and far more than that is something else.
const maxLeafBreaks = 12

// leafless is the world as it would be with the leaves the skill may break
// gone.
type leafless struct {
	world path.Blocks
	area  *Area
}

func (l leafless) Block(p protocol.BlockPos) (string, bool) {
	name, known := l.world.Block(p)
	if known && isLeaves(name) && (l.area == nil || l.area.contains(p)) {
		return "air", true
	}
	return name, known
}

// leafWay is the walk to a log's drop through the canopy: a small oak's leaves
// start at head height, so no cell beside the trunk can be stood in as it is.
type leafWay struct {
	to    protocol.BlockPos
	nav   *navigator
	brk   cellBreak
	block []protocol.BlockPos
	// How many leaves the way has taken on to break.
	taken int
}

// openLeafWay says whether leaves are all that keep the unit from the drop.
// Only a felled log earns this: the leaves beside anything else may be a hedge
// somebody planted.
func (m *Mine) openLeafWay(p act.Pose) *leafWay {
	rest := m.dropRest()
	if !strings.HasSuffix(m.block, "_log") || collectable(m.world, rest, p) {
		return nil
	}
	to, ok := pickupCellAt(leafless{m.world, m.area}, rest, p)
	if !ok {
		return nil
	}
	return &leafWay{to: to}
}

// next plans the way again from where the unit is: it gives the leaves in the
// way of the first blocked move and the cell to break them from.
func (w *leafWay) next(world path.Blocks, area *Area, p act.Pose) (from protocol.BlockPos, leaves []protocol.BlockPos, err error) {
	at := cellOf(p.Feet)
	route, err := path.FindFromPos(leafless{world, area}, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), w.to, 0)
	if err != nil {
		return at, nil, err
	}
	for _, c := range route {
		// Going down, the body crosses at the height it left before it drops.
		top := max(c.Y(), at.Y()) + 1
		columns := []sweep{{c.X(), c.Z(), c.Y(), top}}
		// A diagonal move sweeps both cells beside it, but nothing under the
		// feet.
		if c.X() != at.X() && c.Z() != at.Z() {
			low := max(c.Y(), at.Y())
			columns = append(columns, sweep{c.X(), at.Z(), low, top}, sweep{at.X(), c.Z(), low, top})
		}
		// A step up needs room over the cell it starts from.
		if c.Y() > at.Y() {
			columns = append(columns, sweep{at.X(), at.Z(), c.Y(), top})
		}
		for _, col := range columns {
			for y := col.low; y <= col.high; y++ {
				b := protocol.BlockPos{col.x, y, col.z}
				name, known := world.Block(b)
				if known && isLeaves(name) && (area == nil || area.contains(b)) && !slices.Contains(leaves, b) {
					leaves = append(leaves, b)
				}
			}
		}
		if len(leaves) > 0 {
			return at, leaves, nil
		}
		at = c
	}
	return at, nil, nil
}

// sweep is the part of one column a move carries the body through.
type sweep struct{ x, z, low, high int32 }

var errLeafWayShut = errors.New("no way through the leaves")

// step walks and breaks until the way to the drop is open. It reports done
// once there is nothing left to clear, sending no input then.
func (w *leafWay) step(m *Mine, a Actuator, p act.Pose) (done bool, err error) {
	if w.nav != nil {
		st, err := w.nav.step(a)
		if st == Running {
			return false, nil
		}
		w.nav = nil
		if st == Failed {
			return false, err
		}
		p = a.Pose()
	}
	if len(w.block) == 0 {
		from, leaves, err := w.next(m.world, m.area, p)
		if err != nil || len(leaves) == 0 {
			return err == nil, err
		}
		if centre(leaves[0]).Sub(eyeOf(p.Feet)).Len() > mineReach {
			if from == cellOf(p.Feet) {
				return false, errLeafWayShut
			}
			w.nav = newNavigator(m.world, from, arriveSlack)
			return false, idle(a, p)
		}
		if w.taken += len(leaves); w.taken > maxLeafBreaks {
			return false, errLeafWayShut
		}
		w.block, w.brk = leaves, cellBreak{}
	}
	if w.brk.name == "" {
		name, known := m.world.Block(w.block[0])
		if !known || !isLeaves(name) {
			w.block = w.block[1:]
			return false, idle(a, p)
		}
		w.brk = cellBreak{pos: w.block[0], name: name}
	}
	gone, err := driveBreak(m.world, &w.brk, a, p)
	switch {
	case errors.Is(err, errBlockUnbroken):
		return false, err
	case err != nil:
		return false, tickError{err}
	}
	if gone {
		w.block, w.brk = w.block[1:], cellBreak{}
		return false, idle(a, p)
	}
	return false, nil
}

// idle holds the unit still for a tick.
func idle(a Actuator, p act.Pose) error {
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return tickError{err}
	}
	return nil
}

// abort releases the server's break session on a leaf.
func (w *leafWay) abort(a Actuator) {
	if w == nil || !w.brk.open {
		return
	}
	w.brk.open = false
	p := a.Pose()
	_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: w.brk.pos, Phase: act.BreakAbort}})
}
