package life

import (
	"context"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

// Why the last target was dropped, as logged on defend_ended. A fight that
// ends because the mob left or died has no giveUp and logs endGone.
const (
	endGone        = "gone"
	endNoStandCell = "no_stand_cell"
	endNoPath      = "no_path"
	endFightLimit  = "fight_limit"
)

// bodyCentre is how high above an entity's feet a swing is aimed.
const bodyCentre = 0.9

// Engaged advances the life's clock by one tick and says whether the unit
// must fight or flee instead of working or idling. The runner calls it once
// every tick, whatever the unit is doing.
func (l *Life) Engaged(p act.Pose, s belief.Snapshot) bool {
	l.tick++
	l.noteLife(s)
	hurt, d := l.sense(p, l.cfg.Defend)
	if !l.cfg.Defend {
		return false
	}
	if hurt {
		l.noteHurt(p)
	}
	l.telemetryTick(d)
	if l.warrior != nil {
		l.perchTick(p)
		return l.warriorEngaged(p, s, hurt)
	}
	l.baselineNote(s)
	l.lookAgain(p)

	var (
		best  belief.Entity
		bestD = math.MaxFloat64
	)
	l.ents.Each(func(e belief.Entity) {
		if e.Player {
			return
		}
		k := kindOf(e.Type)
		suspect := l.isSuspect(e.ID)
		if k == other || (k == provoked && !suspect) {
			return
		}
		if math.Abs(float64(e.Pos.Y()-p.Feet.Y())) > threatHeight {
			return
		}
		d := horizontal(p.Feet, e.Pos)
		limit := threatRange
		switch {
		case suspect:
			limit = shooterRange
		case k == flee:
			limit = l.creeperLimit(e)
		}
		if d > limit {
			return
		}
		meleeExempt := (suspect || l.unreachedMob(e) != nil) && inMeleeReach(p, e)
		if l.ignore[e.ID] > l.tick && !meleeExempt {
			return
		}
		if l.standsOff(p, e) || l.leftAlone(p, e) {
			return
		}
		if rank := l.threatRank(e, d); rank < bestD {
			best, bestD = e, rank
		}
	})

	m := modeFight
	switch {
	case best.ID != 0:
		low := s.HealthKnown && s.Health <= l.retreatAt()
		if (low || kindOf(best.Type) == flee) && l.retreating < retreatLimit {
			m = modeRetreat
		}
		m = l.baselineMode(p, s, best, m)
	case l.attackerPlayer && l.tick < l.attackerUntil && l.tick < l.stepBackEnd():
		if e, ok := l.ents.Get(l.attacker); ok && horizontal(p.Feet, e.Pos) <= attributionRange*2 {
			best, m = e, modeStepBack
		}
	}

	best, m = l.drainAdjust(p, best, m, hurt)
	return l.engage(p, s, best, m)
}

// engage adopts the target and mode this tick chose, and ends the fight once
// the target is gone and the grace has run out.
func (l *Life) engage(p act.Pose, s belief.Snapshot, best belief.Entity, m mode) bool {
	if best.ID != 0 {
		// A new target outranks an earlier giveUp: the fight no longer ends
		// because of the mob that was dropped.
		l.endReason = ""
		l.target, l.mode = best, m
		l.ranFrom = 0
		l.endWait("threat")
		if m == modeRetreat {
			l.ranFrom = best.ID
		}
		l.holdUntil = l.tick + graceTicks
		if !l.engaged {
			l.engaged, l.engagedAt, l.retreating = true, l.tick, 0
			l.lastAttack = l.tick - attackEvery
			l.fightStarted()
			l.logEvent("defend_started", map[string]any{"entity": name(best.Type), "mode": modeName(m)})
		}
		if m == modeRetreat {
			l.retreating++
		}
		if _, ok := l.fightTicks[best.ID]; !ok && len(l.fightTicks) >= maxIgnored {
			clear(l.fightTicks)
		}
		l.fightTicks[best.ID]++
		// A warrior fights a boss for as long as the boss stands; the limit
		// is the reactive defence's way out of a going-nowhere fight, and
		// approach's own give-ups cover an unreachable target.
		if l.warrior == nil && l.fightTicks[best.ID] > fightLimit && !(l.isSuspect(best.ID) && inMeleeReach(p, best)) {
			l.giveUp(best.ID, endFightLimit)
		}
		return true
	}

	l.target = belief.Entity{}
	if l.drainHold() {
		return true
	}
	l.brokeOff()
	held, why := l.waitsOut(p, s)
	if held {
		l.startWait(s.Health)
		// A wait can span many fights, so each back-off starts its own count,
		// or their ticks add up to a cornered unit that turns on the next mob.
		l.retreating = 0
		return true
	}
	l.endWait(why)
	if l.engaged {
		l.engaged = false
		l.chase, l.flee = nil, nil
		reason := l.endReason
		if reason == "" {
			reason = endGone
		}
		l.endReason = ""
		l.logEvent("defend_ended", l.endFields(map[string]any{"ticks": l.tick - l.engagedAt, "reason": reason}))
	}
	return false
}

func (l *Life) isSuspect(id uint64) bool {
	return id == l.attacker && !l.attackerPlayer && l.tick < l.attackerUntil
}

func inMeleeReach(p act.Pose, e belief.Entity) bool {
	return horizontal(p.Feet, e.Pos) <= meleeReach &&
		math.Abs(float64(e.Pos.Y()-p.Feet.Y())) <= reachHeight
}

func modeName(m mode) string {
	switch m {
	case modeRetreat:
		return "retreat"
	case modeStepBack:
		return "step_back"
	case modeRegroup:
		return "regroup"
	}
	return "fight"
}

// stepBackEnd is when a player's blow stops being answered by backing away.
func (l *Life) stepBackEnd() uint64 { return l.attackerUntil - attackerTicks + stepBackTicks }

// noteHurt blames what most likely hit the unit. A blow from nothing known
// (a fall, fire, hunger) leaves the unit's behaviour alone.
func (l *Life) noteHurt(p act.Pose) {
	l.reconsider()
	e, player, ok := l.suspect(p)
	if !ok {
		return
	}
	l.attacker, l.attackerPlayer = e.ID, player
	delete(l.breakOffs, e.ID)
	delete(l.waited, e.ID)
	who := attackerName(e, player)
	l.logEvent("hurt_by", map[string]any{"entity": who})
	l.attackerUntil = l.tick + attackerTicks
	t := &l.tel
	t.attackerType, t.attackerAt, t.attributed = who, l.tick, true
}

// suspect finds what most likely hit a unit standing at p: a hostile mob
// close by or, for a shooter, farther off, else a player beside it. It reads
// only the entities, so the read loop may call it too.
func (l *Life) suspect(p act.Pose) (e belief.Entity, player, ok bool) {
	var (
		mob, pl             belief.Entity
		mobD, playerD       = math.MaxFloat64, math.MaxFloat64
		mobSeen, playerSeen bool
	)
	l.ents.Each(func(e belief.Entity) {
		d := horizontal(p.Feet, e.Pos)
		switch {
		case e.Player:
			if d <= attributionRange && d < playerD {
				pl, playerD, playerSeen = e, d, true
			}
		case kindOf(e.Type) != other && (kindOf(e.Type) != provoked || inMeleeReach(p, e)):
			limit := attributionRange
			if shooters[name(e.Type)] {
				limit = shooterRange
			}
			if d <= limit && d < mobD {
				mob, mobD, mobSeen = e, d, true
			}
		}
	})
	switch {
	case mobSeen && (!playerSeen || mobD < playerD):
		return mob, false, true
	case playerSeen:
		return pl, true, true
	}
	return belief.Entity{}, false, false
}

// attackerName is how logs and metrics name an attacker: its type, or player.
func attackerName(e belief.Entity, player bool) string {
	if player {
		return "player"
	}
	return name(e.Type)
}

// giveUp stops considering a mob a threat for a while: it cannot be reached,
// or the fight with it is going nowhere. The reason is what defend_ended
// reports if no other target takes over.
func (l *Life) giveUp(id uint64, reason string) {
	l.endReason = reason
	if len(l.ignore) >= maxIgnored {
		clear(l.ignore)
		clear(l.fightTicks)
	}
	l.ignore[id] = l.tick + ignoreTicks
	delete(l.fightTicks, id)
	l.chase = nil
}

// Fight sends this tick's input while engaged: it faces the threat, then
// closes in and strikes, backs away, or stands its ground. A warrior fights
// its own fight, on its role's terms.
func (l *Life) Fight(ctx context.Context, a skill.Actuator, s belief.Snapshot) error {
	l.idle = idleState{}
	if l.warrior != nil {
		if left, err := l.leaveBreath(ctx, a, s); left || err != nil {
			return err
		}
		return l.warriorFight(ctx, a, s)
	}
	if l.fightMeal(a, s) || l.waitMeal(a, s) {
		l.stopKit(a)
		l.stopInventory(a)
		l.stopRecover()
		return l.eating(a, s)
	}
	l.stopEating(a, s)
	l.stopKit(a)
	l.stopInventory(a)
	l.stopRecover()
	l.stopHome()
	if l.stopNight(a) {
		// Leaving the bed or the room took this tick's input; the fight
		// begins on the next.
		return nil
	}
	e, ok := l.ents.Get(l.target.ID)
	p := a.Pose()
	if l.target.ID == 0 || !ok {
		l.stowShield(a)
		// Walking only goes forward, so a step back turns away from the
		// player; the hold after it turns round to face them again.
		if l.mode == modeStepBack && l.attackerPlayer {
			if pl, ok := l.ents.Get(l.attacker); ok {
				return l.stillFacing(a, p, pl)
			}
		}
		return l.still(a)
	}
	if done, err := l.baselineFight(ctx, a, p, e, s); done {
		return err
	}
	switch l.mode {
	case modeRetreat:
		return l.retreat(ctx, a, p, e, 8)
	case modeStepBack:
		return l.retreat(ctx, a, p, e, 4)
	}
	if inMeleeReach(p, e) {
		return l.strike(a, p, e, s)
	}
	return l.approach(ctx, a, p, e)
}

func (l *Life) face(p act.Pose, e belief.Entity) act.Input {
	yaw, pitch := lookAt(p.Feet.Add(mgl32.Vec3{0, 1.62, 0}), e.Pos.Add(mgl32.Vec3{0, bodyCentre, 0}))
	return act.Input{Yaw: yaw, Pitch: pitch}
}

// strike turns to the mob, holds the best weapon and hits on the cadence.
func (l *Life) strike(a skill.Actuator, p act.Pose, e belief.Entity, s belief.Snapshot) error {
	slot, held := loadout(s)
	if (s.HeldKnown && s.HeldSlot != slot) || (!s.HeldKnown && held.Name != "") {
		if err := a.SelectHotbar(slot, held); err != nil {
			return err
		}
	}
	if err := a.Tick(l.face(p, e)); err != nil {
		return err
	}
	if l.tick-l.lastAttack >= attackEvery {
		l.lastAttack = l.tick
		// An item the server never listed cannot be quoted; the swing is
		// skipped rather than failing the whole fight.
		if a.Attack(e.ID, slot, held) == nil {
			delete(l.unreached, e.ID)
			l.noteSwing(e, false)
		}
	}
	return nil
}

// approach walks toward the mob. Mobs mostly come to the unit, so the walk is
// replanned only when the mob has moved to another cell.
func (l *Life) approach(ctx context.Context, a skill.Actuator, p act.Pose, e belief.Entity) error {
	cell := cellOf(e.Pos)
	if l.chase == nil || (l.tick-l.chaseAt >= chaseEvery && l.chaseGoal != cell && !skill.Holds(l.chase, cell)) {
		goal, ok := l.standNear(cell)
		if !ok {
			l.giveUp(e.ID, endNoStandCell)
			l.noteUnreached(p, e)
			return l.stillFacing(a, p, e)
		}
		if l.warrior == nil && !l.wayBack(cellOf(p.Feet), goal) {
			l.giveUp(e.ID, endNoPath)
			l.noteUnreached(p, e)
			return l.stillFacing(a, p, e)
		}
		l.chase = skill.NewNavigate(l.footing(), l.self, goal, chaseWithin)
		l.chaseGoal, l.chaseAt = cell, l.tick
	}
	switch st, _ := l.chase.Step(ctx, a); st {
	case skill.Running:
		return nil
	case skill.Failed:
		l.giveUp(e.ID, endNoPath)
		l.noteUnreached(p, e)
	}
	return l.stillFacing(a, p, e)
}

func (l *Life) stillFacing(a skill.Actuator, p act.Pose, e belief.Entity) error {
	return a.Tick(l.face(p, e))
}

// standNear finds a cell to walk to that is at or beside the mob's own.
func (l *Life) standNear(cell protocol.BlockPos) (protocol.BlockPos, bool) {
	world := l.footing()
	if c, ok := cellAt(world, cell.X(), cell.Z(), cell.Y()); ok {
		return c, true
	}
	for _, d := range [...][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}} {
		if c, ok := cellAt(world, cell.X()+d[0], cell.Z()+d[1], cell.Y()); ok {
			return c, true
		}
	}
	return protocol.BlockPos{}, false
}
