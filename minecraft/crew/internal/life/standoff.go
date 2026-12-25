package life

import (
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const (
	// A shooter the unit has got clear of this many times, and that never hit
	// it, is not coming: it is the unit's own walk that goes back into range.
	breakOffLimit = 3
	// How far past threatRange a hurt unit still waits for such a shooter to
	// leave.
	standOffMargin = 2.0
	// The search for a way back shares the tick with everything else, so it is
	// short: a chase is, and a way back that takes more is not worth the drop.
	wayBackNodes = 256
)

// standOffShooter says a mob of this type can be left standing. Most drowned
// carry no trident and the unit cannot see which do, so they are left out.
func standOffShooter(entityType string) bool {
	n := name(entityType)
	return shooters[n] && n != "drowned"
}

// brokeOff counts a fight that ended with the unit clear of a shooter it had
// backed away from. Only shooters count: one that means harm hits from where it
// stands, which ends the count, while a melee mob has to come closer.
func (l *Life) brokeOff() {
	id := l.ranFrom
	l.ranFrom = 0
	if l.warrior != nil || id == 0 || l.endReason != "" {
		return
	}
	if e, ok := l.ents.Get(id); !ok || !standOffShooter(e.Type) {
		return
	}
	if _, ok := l.breakOffs[id]; !ok && len(l.breakOffs) >= maxIgnored {
		clear(l.breakOffs)
		clear(l.waited)
	}
	l.breakOffs[id]++
}

// standsOff says the unit no longer runs from e. A hit from it forgets the
// count, and within reach it is fought whatever the count says.
func (l *Life) standsOff(p act.Pose, e belief.Entity) bool {
	return l.breakOffs[e.ID] >= breakOffLimit && !inMeleeReach(p, e)
}

// waitsOut says a hurt unit stays where it got to while a shooter standing off
// is still close, because its health comes before its walk; when it does not,
// why names what let it go. A unit that cannot heal must not be held for good,
// so it waits no longer than fleeHoldTicks in all on one shooter. A wait
// starts as a fight ends. One that the shooter ended by stepping away is taken
// up again with what is left of that time, but only once the shooter is back
// within threatRange, so that one hovering at the outer line does not start and
// stop the unit. There is no wait while a night visit is under way: it would
// hold the unit out of the bed or the room it has to get back to, which a fight
// may have left open.
func (l *Life) waitsOut(p act.Pose, s belief.Snapshot) (held bool, why string) {
	hurt := s.HealthKnown && s.Health <= l.retreatAt()
	if st, ok := baselineUnits.has(l); ok && l.baselineOn() {
		hurt = hurt || st.fleeing
	}
	if !hurt {
		return false, "recovered"
	}
	if l.night.visit != nil {
		return false, "night_visit"
	}
	lapsed := !l.engaged && !l.waiting
	within := threatRange + standOffMargin
	if lapsed {
		within = threatRange
	}
	var near []uint64
	var waited uint64
	why = "left"
	for id, n := range l.breakOffs {
		if n < breakOffLimit || (lapsed && l.waited[id] == 0) {
			continue
		}
		e, ok := l.ents.Get(id)
		if !ok || horizontal(p.Feet, e.Pos) > within || math.Abs(float64(e.Pos.Y()-p.Feet.Y())) > threatHeight {
			continue
		}
		if l.waited[id] >= fleeHoldTicks {
			why = "limit"
			continue
		}
		near = append(near, id)
		waited = max(waited, l.waited[id])
	}
	// Shooters that hold the unit together share one clock, or each in turn
	// would add a wait of its own.
	for _, id := range near {
		l.waited[id] = waited + 1
	}
	return len(near) > 0, why
}

// A wait is logged at each end so that a unit standing still can be explained.
func (l *Life) startWait(health float32) {
	if !l.waiting {
		l.waiting, l.waitBegan = true, l.tick
		l.logEvent("defend_wait_started", map[string]any{"health": health})
	}
}

func (l *Life) endWait(reason string) {
	if l.waiting {
		l.waiting = false
		l.logEvent("defend_wait_ended", map[string]any{"reason": reason, "ticks": l.tick - l.waitBegan})
	}
}

// waitMeal says a waiting unit spends this tick on a meal, starting one if it
// wants one: nothing else tends it while it waits, and healing ends the wait.
func (l *Life) waitMeal(a skill.Actuator, s belief.Snapshot) bool {
	if !l.waiting {
		return false
	}
	if l.eat.active {
		return true
	}
	food, ok := l.wantsMeal(s)
	if !ok {
		return false
	}
	// The retreat may have left the hand busy.
	l.baselineLowerShield(a)
	l.stowShield(a)
	l.cancelDraw(a)
	l.startMeal(food, s)
	return true
}

// wayBack says a walk from from to goal can be walked back. The planner steps
// down farther than a jump climbs, so a chase could end in a pit for good. A
// way back the search does not find within its limit counts as none.
func (l *Life) wayBack(from, goal protocol.BlockPos) bool {
	if goal.Y() >= from.Y()-1 {
		return true
	}
	_, err := path.Find(l.world, goal, from, wayBackNodes)
	return err == nil
}
