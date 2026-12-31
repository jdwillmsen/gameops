package life

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
)

const (
	// Four bread fill an empty food bar, and leave the chest for the next time.
	foodTake = 4
	// After a move to the hotbar, belief may be slower than the server's
	// answer, so another is not asked for at once.
	foodHoldRest = 100
	// The actuator asks again for a move the server never answers, so the
	// whole of it is bounded here: ten seconds.
	foodHoldLimit = 200
)

// holder can move a carried stack onto the hotbar.
type holder interface {
	Hold(item string, n int) error
}

type foodState struct {
	// hungry is set while the unit wants food and has none on its hotbar.
	hungry bool
	since  uint64
	visit  skill.Skill
	// bringing is a move to the hotbar under way.
	bringing             bool
	startedAt, broughtAt uint64
	// blockedUntil and holdUntil are the ticks before which no visit and no
	// move to the hotbar start.
	blockedUntil, holdUntil uint64
	fails                   int
	// turns counts the visits in a row that found no turn at the chest.
	turns int
	// told holds the troubles this spell without food has already logged.
	told map[string]bool
}

// carriedFood is the richest food held off the hotbar.
func carriedFood(s belief.Snapshot) (string, bool) {
	for _, name := range foodsBestFirst {
		if slices.ContainsFunc(s.Inventory, func(it belief.Item) bool { return it.Name == name && it.Slot >= hotbarSlots }) {
			return name, true
		}
	}
	return "", false
}

// wantsFood says the unit should see to getting food onto its hotbar this
// tick, from its pack or from its food chest. It interrupts a task, as a meal
// does: a task can outlast what a hungry unit has left.
func (l *Life) wantsFood(s belief.Snapshot) bool {
	f := &l.food
	if f.visit != nil || f.bringing {
		return true
	}
	if l.cfg.FoodChest == nil || !l.cfg.Eat || s.Sleeping || s.Creative || !s.HungerKnown || l.kit.visit != nil {
		return false
	}
	if _, ok := pickFood(s.Inventory, s.Hunger); ok {
		f.hungry, f.told, f.fails, f.turns = false, nil, 0, 0
		return false
	}
	if s.Hunger >= fullHunger || s.Hunger > l.eatLimit(s, l.working) {
		f.hungry = false
		return false
	}
	if !f.hungry {
		f.hungry, f.since = true, l.tick
	}
	// A unit just spawned has no inventory yet.
	if l.tick-f.since < kitSettleTicks {
		return false
	}
	if _, ok := carriedFood(s); ok {
		return l.tick >= f.holdUntil
	}
	chest := *l.cfg.FoodChest
	dx, dz := float64(s.Position[0])-float64(chest.X()), float64(s.Position[2])-float64(chest.Z())
	return l.tick >= f.blockedUntil && math.Hypot(dx, dz) <= kitReach
}

// tendFood steps the fetch by one tick, always sending one input.
func (l *Life) tendFood(ctx context.Context, a skill.Actuator, s belief.Snapshot) error {
	f := &l.food
	before := a.Ticks()
	if name, ok := carriedFood(s); ok && f.visit == nil {
		l.bringFood(a, name)
	} else if f.visit == nil && f.bringing {
		f.bringing = false
	} else {
		st, err := l.advanceFood(ctx, a, s)
		if st == skill.Running {
			return nil
		}
		l.endFood(err)
	}
	if a.Ticks() == before {
		return l.still(a)
	}
	return nil
}

func (l *Life) bringFood(a skill.Actuator, name string) {
	f := &l.food
	h, ok := a.(holder)
	if !ok {
		f.holdUntil = l.tick + kitMaxBackoff
		return
	}
	if !f.bringing {
		f.broughtAt = l.tick
	}
	err := h.Hold(name, 1)
	f.bringing = errors.Is(err, act.ErrItemMoving) && l.tick-f.broughtAt < foodHoldLimit
	if f.bringing {
		return
	}
	f.holdUntil = l.tick + foodHoldRest
	if err != nil {
		f.holdUntil = l.tick + kitEmptyBackoff
		l.foodTrouble("food_fetch_failed", map[string]any{"error": err.Error()})
	}
}

func (l *Life) advanceFood(ctx context.Context, a skill.Actuator, s belief.Snapshot) (skill.Status, error) {
	f := &l.food
	if f.visit == nil {
		f.visit, f.startedAt = l.newFood(), l.tick
		if err := f.visit.Ready(s); err != nil {
			return skill.Failed, err
		}
	}
	if l.tick-f.startedAt > kitLimit {
		if st, ok := f.visit.(skill.Stopper); ok {
			st.Stop(a)
		}
		return skill.Failed, errors.New("visit took too long")
	}
	st, err := f.visit.Step(ctx, a)
	if st == skill.Failed && err == nil {
		err = errors.New("visit failed")
	}
	return st, err
}

func (l *Life) newFood() skill.Skill {
	if l.makeFood != nil {
		return l.makeFood()
	}
	// Not kept to the hotbar: a unit whose hotbar is full of tools takes the
	// bread into its pack and then swaps it forward.
	opts := []skill.Option{skill.Hurried()}
	if l.log != nil {
		opts = append(opts, skill.WithLogger(l.log))
	}
	return skill.NewWithdrawChest(l.cfg.World, l.self, *l.cfg.FoodChest, map[string]int{"bread": foodTake}, opts...)
}

func (l *Life) endFood(err error) {
	f := &l.food
	full, _ := f.visit.(interface{ Full() bool })
	f.visit = nil
	s := l.self()
	_, onBar := pickFood(s.Inventory, s.Hunger)
	_, carried := carriedFood(s)
	switch {
	case onBar || carried:
		f.fails, f.turns = 0, 0
		l.logEvent("food_fetched", nil)
		return
	case errors.Is(err, skill.ErrNoTurn):
		l.foodTrouble("food_no_turn", nil)
		f.blockedUntil = l.tick + l.turnWait(f.turns)
		f.turns = min(f.turns+1, 8)
	case err != nil:
		l.foodTrouble("food_fetch_failed", map[string]any{"error": err.Error(), "reason_code": task.KitReasonCode(err)})
		f.blockedUntil = l.tick + uint64(min(kitRetryBackoff<<f.fails, kitMaxBackoff))
		f.fails = min(f.fails+1, 8)
	case full != nil && full.Full():
		l.foodTrouble("food_no_room", nil)
		f.blockedUntil = l.tick + kitEmptyBackoff
	default:
		l.foodTrouble("food_chest_empty", nil)
		f.blockedUntil = l.tick + kitEmptyBackoff
	}
}

// foodTrouble logs each kind of trouble once per spell without food, so that
// the retries do not fill the log.
func (l *Life) foodTrouble(event string, fields map[string]any) {
	if l.food.told[event] {
		return
	}
	if l.food.told == nil {
		l.food.told = map[string]bool{}
	}
	l.food.told[event] = true
	l.logEvent(event, fields)
}

// stopFood abandons a fetch a fight interrupts, closing the chest.
func (l *Life) stopFood(a skill.Actuator) {
	f := &l.food
	f.bringing = false
	if f.visit == nil {
		return
	}
	if st, ok := f.visit.(skill.Stopper); ok {
		st.Stop(a)
	}
	f.visit = nil
	f.blockedUntil = l.tick + kitAbortBackoff
}
