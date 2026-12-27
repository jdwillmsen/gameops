package skill

import (
	"errors"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// A fight or a retreat can leave the unit where nothing is in reach, which
// reads the same as the work being gone. These bound the walk back: further off
// than maxReturn it is not the walk this is for, and returnTicks, spent until a
// block breaks again, ends one that is going nowhere.
const (
	maxReturn   = 96
	returnTicks = 1200
	// A cell that cannot be walked to, such as one in a closed cave, leaves a
	// few others worth trying, none of them right beside it.
	maxReturnTries = 3
	triedSpacing   = 4
	// A search counts a block of height as this many along the ground, so the
	// ground the unit works at comes before what is under it.
	heightWeight = 4
	// Roughly the world lookups a search makes in one tick. A large area takes
	// seconds in all, during which the unit can still move and fight.
	searchBudget = 8000
	// The most lookups asking whether one cell can be stood in takes.
	standableLookups = 8
)

// Why a Mine gave up for want of a block, as logged: the message of the
// failure does not tell these apart.
const (
	whyTooFar    = "too_far"
	whyNoneLeft  = "none_left"
	whyNoWay     = "no_way"
	whyNotLoaded = "not_loaded"
	whyDropLost  = "drop_lost"
)

// How far round a stand cell a block can be and still be in reach of it.
const workSpan = 4

// box is an inclusive box of positions swept one index at a time.
type box struct{ lo, hi protocol.BlockPos }

func (b box) size() int {
	return int(b.hi.X()-b.lo.X()+1) * int(b.hi.Y()-b.lo.Y()+1) * int(b.hi.Z()-b.lo.Z()+1)
}

func (b box) at(i int) protocol.BlockPos {
	dy, dz := int(b.hi.Y()-b.lo.Y()+1), int(b.hi.Z()-b.lo.Z()+1)
	return protocol.BlockPos{b.lo.X() + int32(i/(dy*dz)), b.lo.Y() + int32(i/dz%dy), b.lo.Z() + int32(i%dz)}
}

// workSearch looks for the best cell to work the area from, a tick's share at
// a time: first where the blocks still are, then the cells around them.
type workSearch struct {
	feet  mgl32.Vec3
	level float32

	sweep box
	next  int
	// cells says the blocks have been found and the sweep is over cells.
	cells   bool
	found   bool
	wanted  box
	offsets []protocol.BlockPos

	best   protocol.BlockPos
	cost   float32
	chosen bool
}

func (m *Mine) newSearch(p act.Pose) *workSearch {
	level := p.Feet.Y()
	if m.spot != nil {
		level = float32(m.spot.Y())
	}
	return &workSearch{feet: p.Feet, level: level, sweep: box{m.area.Min, m.area.Max}, offsets: reachOffsets(m.climb)}
}

// wants says whether a block is one the unit would break.
func (m *Mine) wants(b protocol.BlockPos) bool {
	if m.area != nil && !m.area.contains(b) {
		return false
	}
	name, known := m.world.Block(b)
	return known && name == m.block && !m.skip[b]
}

// run carries the search on for one tick and says whether it has finished.
func (s *workSearch) run(m *Mine) bool {
	for spent := 0; spent < searchBudget; spent++ {
		if s.next >= s.sweep.size() {
			if s.cells || !s.found {
				return true
			}
			low := protocol.BlockPos{workSpan, workSpan + m.climb, workSpan}
			s.sweep = box{offsetBy(s.wanted.lo, low, -1), offsetBy(s.wanted.hi, protocol.BlockPos{workSpan, workSpan, workSpan}, 1)}
			s.next, s.cells = 0, true
		}
		c := s.sweep.at(s.next)
		s.next++
		if !s.cells {
			if m.wants(c) {
				s.want(c)
			}
			continue
		}
		at := centre(c)
		dy := heightWeight * (float32(c.Y()) - s.level)
		dx, dz := at.X()-s.feet.X(), at.Z()-s.feet.Z()
		cost := dx*dx + dz*dz + dy*dy
		if s.chosen && cost >= s.cost || !nearEnough(c, s.feet) || m.triedNear(c) {
			continue
		}
		spent += standableLookups
		if !path.Standable(m.world, c) {
			continue
		}
		reached, looked := m.inReachFrom(c, s.offsets)
		spent += looked
		if reached {
			s.best, s.cost, s.chosen = c, cost, true
		}
	}
	return false
}

func (s *workSearch) want(b protocol.BlockPos) {
	if !s.found {
		s.found, s.wanted = true, box{b, b}
		return
	}
	for i := range b {
		s.wanted.lo[i], s.wanted.hi[i] = min(s.wanted.lo[i], b[i]), max(s.wanted.hi[i], b[i])
	}
}

// inReachFrom says whether some wanted block is in reach of a cell, and how
// many blocks it looked at to find out.
func (m *Mine) inReachFrom(c protocol.BlockPos, offsets []protocol.BlockPos) (bool, int) {
	for i, o := range offsets {
		if m.wants(offsetBy(c, o, 1)) {
			return true, i + 1
		}
	}
	return false, len(offsets)
}

// reachOffsets are the blocks, relative to a stand cell, in reach from it or
// from up to climb blocks above it, the block under the feet left out.
func reachOffsets(climb int32) []protocol.BlockPos {
	var out []protocol.BlockPos
	for dx := int32(-workSpan); dx <= workSpan; dx++ {
		for dz := int32(-workSpan); dz <= workSpan; dz++ {
			for dy := int32(-workSpan); dy <= workSpan+climb; dy++ {
				if dx == 0 && dz == 0 && dy == -1 {
					continue
				}
				b := protocol.BlockPos{dx, dy, dz}
				for h := int32(0); h <= climb; h++ {
					if centre(b).Sub(standEye(protocol.BlockPos{0, h, 0})).Len() <= mineReach-arriveSlack {
						out = append(out, b)
						break
					}
				}
			}
		}
	}
	return out
}

func nearEnough(c protocol.BlockPos, feet mgl32.Vec3) bool {
	from := cellOf(feet)
	return math.Hypot(float64(c.X()-from.X()), float64(c.Z()-from.Z())) <= maxReturn
}

// standsAt says the unit is as good as on the cell already, so that walking to
// it would change nothing.
func standsAt(c protocol.BlockPos, p act.Pose) bool {
	d := centre(c).Sub(p.Feet)
	return math.Hypot(float64(d.X()), float64(d.Z())) <= 1 && math.Abs(float64(float32(c.Y())-p.Feet.Y())) <= 1
}

func (m *Mine) triedNear(c protocol.BlockPos) bool {
	for _, t := range m.tried {
		if centre(c).Sub(centre(t)).Len() <= triedSpacing {
			return true
		}
	}
	return false
}

// spotCell is the cell the unit last worked from, if it is worth going back to
// without searching: a block is still in reach of it or, with no area to
// search, it is far enough off that what is there cannot be seen from here.
func (m *Mine) spotCell(p act.Pose) (protocol.BlockPos, bool) {
	if m.spot == nil || m.triedNear(*m.spot) || !nearEnough(*m.spot, p.Feet) || standsAt(*m.spot, p) {
		return protocol.BlockPos{}, false
	}
	if m.area == nil && centre(*m.spot).Sub(p.Feet).Len() > float32(m.radius)/2 {
		return *m.spot, true
	}
	reached, _ := m.inReachFrom(*m.spot, reachOffsets(m.climb))
	return *m.spot, reached
}

// startReturn begins looking for the way back to the work, once for each time
// the unit is found away from it.
func (m *Mine) startReturn() bool {
	// A unit that climbs has logs near it to deal with from where it is.
	if m.hold || m.seek != nil || m.returned || m.returnSpent >= returnTicks || m.area == nil && m.spot == nil || m.climb > 0 && m.nearest <= float32(m.radius)/2 {
		return false
	}
	m.phase, m.nav = mSearch, nil
	return true
}

// searchStep sends one input whatever it decides, so that no run of failures
// can go round inside a single tick.
func (m *Mine) searchStep(a Actuator) outcome {
	p := a.Pose()
	cell, ok := protocol.BlockPos{}, false
	if m.search == nil {
		cell, ok = m.spotCell(p)
	}
	switch {
	case ok:
		m.setOff(p, cell)
	case m.area == nil:
		m.returned, m.phase = true, mFind
	default:
		if m.search == nil {
			m.search = m.newSearch(p)
		}
		if m.search.run(m) {
			m.searched(p)
		}
	}
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return m.failed(a, err)
	}
	return outcome{st: Running}
}

// searched acts on a finished search, and keeps what it says about why there is
// nothing to do, so that a failure need not search again.
func (m *Mine) searched(p act.Pose) {
	s := m.search
	m.search = nil
	if s.chosen && !standsAt(s.best, p) {
		m.setOff(p, s.best)
		return
	}
	m.returned, m.phase = true, mFind
	switch {
	case m.why == whyTooFar:
	case s.found:
		m.why = whyNoWay
	case m.areaUnloaded():
		m.why = whyNotLoaded
	default:
		m.why = whyNoneLeft
	}
}

func (m *Mine) setOff(p act.Pose, cell protocol.BlockPos) {
	// Logged once, however many fights break the walk up.
	if m.log != nil && !m.walkLogged {
		m.walkLogged = true
		m.log.Info("mine_walk_back", map[string]any{"block": m.block, "distance": int(centre(cell).Sub(p.Feet).Len())})
	}
	m.why, m.dest = whyTooFar, cell
	m.phase, m.nav = mReturn, newNavigator(m.world, cell, arriveSlack)
}

func (m *Mine) returnStep(a Actuator) outcome {
	if m.returnSpent < returnTicks {
		st, err := m.nav.step(a)
		var te tickError
		switch {
		case errors.As(err, &te):
			return m.failed(a, te.err)
		case st == Running:
			m.returnSpent++
			return outcome{st: Running}
		case st == Done:
			m.why = ""
			// What the walk was for may have gone on the way, as to another
			// unit, so the next loss of reach may set off again.
			if reached, _ := m.inReachFrom(m.dest, reachOffsets(m.climb)); !reached {
				m.walkFails, m.phase, m.nav = 0, mFind, nil
				return next
			}
		default:
			if m.tried = append(m.tried, m.dest); len(m.tried) < maxReturnTries {
				m.phase, m.nav = mSearch, nil
				return next
			}
		}
	}
	// Look from here, and do not set off again until a block has broken.
	m.returned, m.walkFails, m.phase, m.nav = true, 0, mFind, nil
	return next
}

// foundWork forgets the last walk back, the work having been reached since.
func (m *Mine) foundWork() {
	m.returned, m.walkLogged, m.returnSpent, m.tried, m.why = false, false, 0, nil, ""
}

// logNoSource reports why the skill gave up. It is apart from the failure
// because a Fell goes on to try a pillar after its Mine finds nothing. left is
// how many cut blocks' drops the caller knows never arrived.
func (m *Mine) logNoSource(left int) {
	if m.log == nil {
		return
	}
	why := m.why
	if why == "" {
		switch {
		case m.nearest < noneSeen:
			why = whyNoWay
		case m.unseen:
			why = whyNotLoaded
		default:
			why = whyNoneLeft
		}
	}
	fields := map[string]any{"block": m.block, "why": why, "walked_back": m.walkLogged}
	if left > 0 {
		fields["why"], fields["left"] = whyDropLost, left
	}
	m.log.Info("mine_no_source", fields)
}

func (m *Mine) areaUnloaded() bool {
	for x := m.area.Min.X(); ; x = min(x+16, m.area.Max.X()) {
		for z := m.area.Min.Z(); ; z = min(z+16, m.area.Max.Z()) {
			if !arrived(m.world, protocol.BlockPos{x, m.area.Max.Y(), z}) {
				return true
			}
			if z == m.area.Max.Z() {
				break
			}
		}
		if x == m.area.Max.X() {
			return false
		}
	}
}

// offsetBy moves a position by an offset, times a sign.
func offsetBy(p, by protocol.BlockPos, sign int32) protocol.BlockPos {
	return protocol.BlockPos{p.X() + sign*by.X(), p.Y() + sign*by.Y(), p.Z() + sign*by.Z()}
}
