package life

import (
	"math"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// drainAdjust turns a draining unit away from fights it would otherwise
// start or keep, using the existing retreat. A hit after the drain, or a
// hostile in melee once the fight has ended, is still answered. A break-off
// that cannot open a gap within retreatLimit falls back to fighting so the
// unit cannot hang in the retreat.
func (l *Life) drainAdjust(p act.Pose, best belief.Entity, m mode, hurt bool) (belief.Entity, mode) {
	if !l.isLeaving() {
		l.drainAt, l.drainHitAt = 0, 0
		l.drainBroke, l.drainFellBack, l.drainFallback = false, false, false
		return best, m
	}
	if l.drainAt == 0 {
		l.drainAt = l.tick
	}
	if hurt {
		l.drainHitAt = l.tick
	}
	if l.drainDefends(p, hurt) {
		l.drainFallback = false
		return best, m
	}
	if l.drainFallback && best.ID != 0 {
		return best, modeFight
	}
	if !l.engaged {
		if m == modeStepBack {
			return best, m
		}
		return belief.Entity{}, modeFight
	}
	target := best
	if target.ID == 0 {
		e, ok := l.ents.Get(l.target.ID)
		if !ok {
			return best, m
		}
		target = e
	}
	if l.retreating >= retreatLimit {
		if !l.drainFellBack {
			l.drainFellBack = true
			l.logEvent("drain_fight_fallback", map[string]any{"entity": name(target.Type)})
		}
		l.drainFallback = true
		return target, modeFight
	}
	if !l.drainBroke {
		l.drainBroke = true
		l.logEvent("drain_broke_off", map[string]any{"entity": name(target.Type)})
	}
	return target, modeRetreat
}

// drainDefends is a blow after the drain began, or a hostile in melee once
// the unit is no longer in the fight it is breaking off.
func (l *Life) drainDefends(p act.Pose, hurt bool) bool {
	if hurt {
		return true
	}
	if l.drainHitAt >= l.drainAt && l.drainHitAt != 0 && l.tick < l.attackerUntil {
		return true
	}
	if l.engaged {
		return false
	}
	blocked := false
	l.ents.Each(func(e belief.Entity) {
		if blocked || e.Player {
			return
		}
		k := kindOf(e.Type)
		if k == other || (k == provoked && !l.isSuspect(e.ID)) {
			return
		}
		if math.Abs(float64(e.Pos.Y()-p.Feet.Y())) > threatHeight {
			return
		}
		if inMeleeReach(p, e) {
			blocked = true
		}
	})
	return blocked
}

// drainHold is how long a fight lingers after the threat is gone. A draining
// unit ends at once so the return of its items can start.
func (l *Life) drainHold() bool {
	return l.tick <= l.holdUntil && !l.isLeaving()
}
