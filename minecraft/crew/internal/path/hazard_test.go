package path_test

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape/blocktable"
)

type live map[protocol.BlockPos]string

func (w live) Block(p protocol.BlockPos) (string, bool) {
	if n, ok := w[p]; ok {
		return n, true
	}
	return "air", true
}

// floor is stone from 0 to 11 each way, its surface at y 1.
func floor() live {
	w := live{}
	for x := int32(0); x < 12; x++ {
		for z := int32(0); z < 12; z++ {
			w[protocol.BlockPos{x, 0, z}] = "stone"
		}
	}
	return w
}

func liveShapes(t *testing.T) {
	old := shape.Fallback
	shape.Fallback = blocktable.Boxes
	t.Cleanup(func() { shape.Fallback = old })
}

var hazards = []string{"lava", "flowing_lava", "fire", "soul_fire", "magma", "cactus", "campfire", "soul_campfire", "powder_snow", "sweet_berry_bush", "wither_rose", "end_portal", "end_gateway"}

// Lava and magma are a floor's height; the rest stand on the floor.
func level(hazard string) int32 {
	switch hazard {
	case "lava", "flowing_lava", "magma":
		return 0
	}
	return 1
}

func touches(w live, plan []protocol.BlockPos, hazard string) bool {
	for _, p := range plan {
		if w[p] == hazard || w[protocol.BlockPos{p.X(), p.Y() - 1, p.Z()}] == hazard {
			return true
		}
	}
	return false
}

func TestNoWalkCrossesAHazard(t *testing.T) {
	liveShapes(t)
	from, to := protocol.BlockPos{5, 1, 1}, protocol.BlockPos{5, 1, 10}
	for _, h := range hazards {
		// A pool across the whole floor, then one with a way round.
		w := floor()
		for x := int32(0); x < 12; x++ {
			for z := int32(4); z < 8; z++ {
				w[protocol.BlockPos{x, level(h), z}] = h
			}
		}
		if plan, err := path.Find(w, from, to, 0); err == nil {
			t.Errorf("%s: walked across %v", h, plan)
		}
		for z := int32(4); z < 8; z++ {
			w[protocol.BlockPos{11, level(h), z}] = map[bool]string{true: "stone", false: "air"}[level(h) == 0]
		}
		plan, err := path.Find(w, from, to, 0)
		if err != nil || touches(w, plan, h) {
			t.Errorf("%s: way round, plan %v, err %v", h, plan, err)
		}
	}
}

func TestNoDropOrClimbEndsOnLava(t *testing.T) {
	liveShapes(t)
	w := floor()
	for x := int32(0); x < 12; x++ {
		for z := int32(0); z < 6; z++ {
			w[protocol.BlockPos{x, 0, z}] = "lava"
		}
		for z := int32(6); z < 12; z++ {
			for y := int32(1); y <= 3; y++ {
				w[protocol.BlockPos{x, y, z}] = "stone"
			}
		}
	}
	for y := int32(1); y <= 3; y++ {
		w[protocol.BlockPos{5, y, 5}] = "ladder"
	}
	for _, to := range []protocol.BlockPos{{5, 1, 5}, {5, 1, 2}} {
		if plan, err := path.Find(w, protocol.BlockPos{5, 4, 8}, to, 0); err == nil {
			t.Errorf("to %v: planned %v", to, plan)
		}
	}
}

func TestAUnitInAHazardCanPlanOut(t *testing.T) {
	liveShapes(t)
	to := protocol.BlockPos{5, 1, 10}
	for _, h := range hazards {
		w := floor()
		for x := int32(4); x <= 6; x++ {
			for z := int32(1); z <= 3; z++ {
				w[protocol.BlockPos{x, level(h), z}] = h
			}
		}
		if _, err := path.FindFromPos(w, 5.5, 1, 2.5, to, 0); err != nil {
			t.Errorf("%s: standing in the middle of it: %v", h, err)
		}
		if _, err := path.FindFromPos(w, 5.5, 1, 4.2, to, 0); err != nil {
			t.Errorf("%s: standing beside it: %v", h, err)
		}
	}
}

// A unit on safe ground with its body over the edge of a pool, or against a
// line of fire, is off centre, not in the hazard, and gets no route through it.
func TestAUnitBesideAHazardNeverCrossesIt(t *testing.T) {
	liveShapes(t)
	to := protocol.BlockPos{10, 1, 5}
	for _, h := range hazards {
		w := floor()
		for x := int32(6); x <= 7; x++ {
			for z := int32(2); z < 12; z++ {
				w[protocol.BlockPos{x, level(h), z}] = h
			}
		}
		for _, x := range []float32{5.6, 5.71, 5.75, 5.95} {
			plan, err := path.FindFromPos(w, x, 1, 5.5, to, 0)
			if err != nil || touches(w, plan, h) {
				t.Errorf("%s from x %v: plan %v, err %v", h, x, plan, err)
			}
		}
	}
}

// pool is a unit's surroundings with a hazard from x 4 to 6, z 1 to 3.
func pool(hazard string) live {
	w := floor()
	for x := int32(4); x <= 6; x++ {
		for z := int32(1); z <= 3; z++ {
			w[protocol.BlockPos{x, level(hazard), z}] = hazard
		}
	}
	return w
}

// wallOff shuts the far side of the floor behind a wall too high to jump.
func wallOff(w live) {
	for x := int32(-1); x <= 12; x++ {
		for y := int32(1); y <= 3; y++ {
			w[protocol.BlockPos{x, y, 7}] = "stone"
		}
	}
}

// onlyOut asserts that the answer is "no way there", with a plan that still
// leads out of the hazard to somewhere the unit can stand.
func onlyOut(t *testing.T, name string, w live, plan []protocol.BlockPos, err error) {
	t.Helper()
	if !errors.Is(err, path.ErrNoPath) {
		t.Errorf("%s: err %v, want no way there", name, err)
	}
	if len(plan) == 0 || !path.Standable(w, plan[len(plan)-1]) {
		t.Errorf("%s: no way out in %v", name, plan)
	}
}

func TestAUnitInAHazardMovesOutWhenItsGoalCannotBeStoodOn(t *testing.T) {
	liveShapes(t)
	for _, h := range append(hazards, "web") {
		w := pool(h)
		w[protocol.BlockPos{5, 1, 10}], w[protocol.BlockPos{5, 2, 10}] = "stone", "stone"
		// The wall's own cell, and the very cell the unit is in the hazard in.
		for _, to := range []protocol.BlockPos{{5, 1, 10}, {5, 1, 2}} {
			plan, err := path.FindFromPos(w, 5.5, 1, 2.5, to, 0)
			onlyOut(t, h, w, plan, err)
		}
	}
}

func TestAnUnreachableCellIsNotReachableFromInsideAHazard(t *testing.T) {
	liveShapes(t)
	for _, h := range append(hazards, "web") {
		w := pool(h)
		wallOff(w)
		plan, err := path.FindFromPos(w, 5.5, 1, 2.5, protocol.BlockPos{5, 1, 10}, 0)
		onlyOut(t, h, w, plan, err)
	}
}

func TestAUnitInACobwebWalksOut(t *testing.T) {
	liveShapes(t)
	to := protocol.BlockPos{5, 1, 10}
	w := pool("web")
	plan, err := path.FindFromPos(w, 5.5, 1, 2.5, to, 0)
	if err != nil || len(plan) == 0 || plan[len(plan)-1] != to {
		t.Errorf("plan %v, err %v", plan, err)
	}
}

// A cobweb takes nearly all of a jump, so a step up is no way out of one.
func TestAUnitInACobwebDoesNotJumpOut(t *testing.T) {
	liveShapes(t)
	w := floor()
	w[protocol.BlockPos{5, 1, 5}] = "web"
	w[protocol.BlockPos{6, 1, 5}] = "stone"
	plan, err := path.FindFromPos(w, 5.5, 1, 5.5, protocol.BlockPos{6, 2, 5}, 0)
	if err != nil || len(plan) == 0 || plan[0].Y() != 1 {
		t.Errorf("plan %v, err %v; want a walk out before any step up", plan, err)
	}
}
