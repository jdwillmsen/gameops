package life

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// How often the unit looks again for a way to a mob it has left alone, so
	// that digging or a mob that wandered is noticed soon.
	lookAgainEvery = 20
	// A way is searched for one mob at a time, this many nodes a tick, so that
	// a crowd of them behind one wall costs no more than one does.
	lookAgainSlice = 64
	// A way that takes more than this is found by the mob first, which then
	// comes within reach.
	lookAgainNodes = 256
	// A mob this far from where it was left has changed something by itself.
	unreachedMoved = 2.0
	// Well over what gathers round a unit: forgetting one that is still there
	// starts its fights again.
	maxUnreached = 256
	// A way that opened and still could not be walked is believed again only
	// after this long, doubling each time up to the limit, or a plan the walk
	// cannot follow would restart the loop every time the unit moved.
	retryAfter, retryAfterMax = 600, 12000
	// Fire and poison take every mob up again at each blow, so one mob is not
	// logged as left more often than this.
	leftLogEvery = 1200
)

// unreached is what the unit remembers of a melee mob it could not get to.
type unreached struct {
	// typ and unique tell whether an ID still means the same mob.
	typ    string
	unique int64
	tries  int
	// way says a plan to the mob existed when last looked for. Only its
	// appearing counts as a path opening: a plan that was there when the walk
	// failed says nothing until the mob has moved.
	way       bool
	at        mgl32.Vec3
	looked    uint64
	opened    int
	notBefore uint64
	// told says the log has this mob as left, and quiet until when it is not
	// said again.
	told  bool
	quiet uint64
}

// wayLook is the search under way for one of the mobs left alone.
type wayLook struct {
	id    uint64
	m     *unreached
	route *path.Route
}

// noteUnreached counts a fight that ended because the unit could not get to e.
// After breakOffLimit of them e is left alone until it is within reach, the
// unit is hurt, or a way to it opens. Creepers are backed away from rather
// than walked to, and a warrior fights on its role's terms.
func (l *Life) noteUnreached(p act.Pose, e belief.Entity) {
	if l.warrior != nil || kindOf(e.Type) == flee {
		return
	}
	m := l.unreachedMob(e)
	if m == nil {
		if len(l.unreached) >= maxUnreached {
			l.forgetFarthest(p)
		}
		m = &unreached{typ: e.Type, unique: e.UniqueID}
		l.unreached[e.ID] = m
	}
	m.tries++
	if m.tries < breakOffLimit {
		return
	}
	m.at, m.looked = e.Pos, l.tick
	m.way = false
	if r, there := l.wayTo(p, e); r != nil {
		// The route stops at its own budget, so this runs it to its end.
		_, over, err := r.Step(math.MaxInt)
		m.way = over && err == nil
	} else {
		m.way = there
	}
	if m.opened > 0 {
		m.notBefore = l.tick + min(uint64(retryAfter)<<min(m.opened-1, 8), retryAfterMax)
	}
	if l.tick < m.quiet {
		return
	}
	m.told, m.quiet = true, l.tick+leftLogEvery
	why := "no_way"
	if m.way {
		why = "walk_failed"
	}
	l.logEvent("defend_left", map[string]any{"entity": name(e.Type), "reason": why})
}

// takenUp logs the end of a leaving that was logged.
func (l *Life) takenUp(m *unreached, why string) {
	if m.told {
		m.told = false
		l.logEvent("defend_left_ended", map[string]any{"entity": name(m.typ), "reason": why})
	}
}

func (l *Life) forgetFarthest(p act.Pose) {
	var far uint64
	farthest := -1.0
	for id := range l.unreached {
		d := math.MaxFloat64
		if e, ok := l.ents.Get(id); ok {
			d = horizontal(p.Feet, e.Pos)
		}
		if d > farthest {
			far, farthest = id, d
		}
	}
	delete(l.unreached, far)
}

func (l *Life) unreachedMob(e belief.Entity) *unreached {
	m := l.unreached[e.ID]
	if m != nil && (m.typ != e.Type || m.unique != e.UniqueID) {
		delete(l.unreached, e.ID)
		return nil
	}
	return m
}

// leftAlone says the unit no longer goes after e. Within reach it is fought
// whatever the count says.
func (l *Life) leftAlone(p act.Pose, e belief.Entity) bool {
	m := l.unreachedMob(e)
	return m != nil && m.tries >= breakOffLimit && !inMeleeReach(p, e)
}

// lookAgain drops mobs that are gone and searches for a way to those left
// alone and close by, taking the one looked at longest ago. It runs outside
// the entities' lock, which a search would hold against the read loop.
func (l *Life) lookAgain(p act.Pose) {
	var (
		next   belief.Entity
		nextID uint64
		due    *unreached
	)
	for id, m := range l.unreached {
		e, ok := l.ents.Get(id)
		if !ok {
			delete(l.unreached, id)
			continue
		}
		if m.tries < breakOffLimit {
			continue
		}
		// One that goes away, or moves about, may be somewhere the unit can
		// get to when it is next seen, however its last walk ended.
		if horizontal(p.Feet, e.Pos) > threatRange || math.Abs(float64(e.Pos.Y()-p.Feet.Y())) > threatHeight {
			m.way = false
			continue
		}
		if horizontal(m.at, e.Pos) > unreachedMoved {
			m.way, m.at = false, e.Pos
		}
		if l.tick-m.looked < lookAgainEvery {
			continue
		}
		if due == nil || m.looked < due.looked || (m.looked == due.looked && id < nextID) {
			next, nextID, due = e, id, m
		}
	}
	if l.look == nil {
		if due == nil {
			return
		}
		due.looked = l.tick
		r, there := l.wayTo(p, next)
		if r == nil {
			l.looked(nextID, due, there)
			return
		}
		l.look = &wayLook{id: nextID, m: due, route: r}
	}
	_, over, err := l.look.route.Step(lookAgainSlice)
	if over {
		look := l.look
		l.look = nil
		l.looked(look.id, look.m, err == nil)
	}
}

// looked takes in what a search for a way found.
func (l *Life) looked(id uint64, m *unreached, way bool) {
	if l.unreached[id] != m || m.tries < breakOffLimit {
		return
	}
	switch {
	case !way:
		m.way = false
	case !m.way && l.tick >= m.notBefore:
		// One more failure leaves it alone again. Until the backoff ends the
		// way stays news, so one that stays open is still taken.
		m.way = true
		m.tries = breakOffLimit - 1
		m.opened++
		delete(l.ignore, id)
		l.takenUp(m, "way_opened")
	}
}

// wayTo starts the search a chase of e would make: somewhere to stand, a way
// there, and a way back. With no search to run, there says whether the unit
// is already where it would go.
func (l *Life) wayTo(p act.Pose, e belief.Entity) (r *path.Route, there bool) {
	from := cellOf(p.Feet)
	goal, ok := l.standNear(cellOf(e.Pos))
	if !ok || !l.wayBack(from, goal) {
		return nil, false
	}
	if goal == from {
		return nil, true
	}
	return path.NewRoute(l.footing(), p.Feet.X(), p.Feet.Y(), p.Feet.Z(), goal, lookAgainNodes), false
}

// reconsider takes up every mob again after a blow. The blame goes to the
// nearest likely mob, which need not be the one that struck, and a unit must
// not stand by while something it left alone hits it.
func (l *Life) reconsider() {
	for id, m := range l.unreached {
		if m.tries >= breakOffLimit {
			delete(l.ignore, id)
			l.takenUp(m, "hurt")
		}
		m.tries = 0
	}
}
