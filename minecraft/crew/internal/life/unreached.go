package life

import (
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// How often the unit looks again for a way to a mob it has left alone, so
	// that digging or a mob that wandered is noticed within a second.
	lookAgainEvery = 20
	// The same tick-sharing limit as one slice of a walk's plan. A way that
	// takes more is found by the mob first, which then comes within reach.
	lookAgainNodes = 512
	// A way that opened and still could not be walked is believed again only
	// after this long, doubling each time up to the limit, or a plan the walk
	// cannot follow would restart the loop every time the unit moved.
	retryAfter, retryAfterMax = 600, 12000
)

// unreached is what the unit remembers of a melee mob it could not get to.
type unreached struct {
	// typ and unique tell whether an ID still means the same mob.
	typ    string
	unique int64
	tries  int
	// way says a plan to the mob existed at the last look. Only its appearing
	// counts as a path opening: a plan that was there when the walk failed
	// says nothing.
	way       bool
	opened    int
	notBefore uint64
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
		if len(l.unreached) >= maxIgnored {
			clear(l.unreached)
		}
		m = &unreached{typ: e.Type, unique: e.UniqueID}
		l.unreached[e.ID] = m
	}
	m.tries++
	if m.tries < breakOffLimit {
		return
	}
	m.way = l.wayTo(p, e)
	if m.opened > 0 {
		m.notBefore = l.tick + min(uint64(retryAfter)<<min(m.opened-1, 8), retryAfterMax)
	}
	why := "no_way"
	if m.way {
		why = "walk_failed"
	}
	l.logEvent("defend_left", map[string]any{"entity": name(e.Type), "reason": why})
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
// alone and close by. It runs outside the entities' lock, which a search would
// hold against the read loop.
func (l *Life) lookAgain(p act.Pose) {
	if l.tick%lookAgainEvery != 0 {
		return
	}
	for id, m := range l.unreached {
		e, ok := l.ents.Get(id)
		if !ok {
			delete(l.unreached, id)
			continue
		}
		if m.tries < breakOffLimit || horizontal(p.Feet, e.Pos) > threatRange {
			continue
		}
		way := l.wayTo(p, e)
		if way && !m.way && l.tick >= m.notBefore {
			// One more failure leaves it alone again.
			m.tries = breakOffLimit - 1
			m.opened++
			delete(l.ignore, id)
			l.logEvent("defend_left_ended", map[string]any{"entity": name(e.Type), "reason": "way_opened"})
		}
		m.way = way
	}
}

// wayTo asks what a chase of e would: somewhere to stand, a way there, and a
// way back.
func (l *Life) wayTo(p act.Pose, e belief.Entity) bool {
	goal, ok := l.standNear(cellOf(e.Pos))
	if !ok || !l.wayBack(cellOf(p.Feet), goal) {
		return false
	}
	_, err := path.FindFromPos(l.footing(), p.Feet.X(), p.Feet.Y(), p.Feet.Z(), goal, lookAgainNodes)
	return err == nil
}

// reconsider takes up every mob again after a blow. The blame goes to the
// nearest likely mob, which need not be the one that struck, and a unit must
// not stand by while something it left alone hits it.
func (l *Life) reconsider() {
	for id, m := range l.unreached {
		if m.tries >= breakOffLimit {
			delete(l.ignore, id)
			l.logEvent("defend_left_ended", map[string]any{"entity": name(m.typ), "reason": "hurt"})
		}
		m.tries = 0
	}
}
