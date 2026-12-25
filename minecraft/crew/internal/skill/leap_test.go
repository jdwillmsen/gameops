package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// columns builds two-wide columns, one gap apart, along z over a floor, their
// tops at the given heights.
func columns(heights ...int32) simWorld {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 16, 23)
	for i, h := range heights {
		z := int32(3 * i)
		w.fill("dirt", 3, 1, z, 4, h, z+1)
	}
	// Stairs up to the first, so a miss has a way back.
	for i := int32(1); i < heights[0]; i++ {
		w.fill("dirt", 4+i, 1, 0, 4+i, heights[0]-i, 0)
	}
	return w
}

func TestNavigateLeapsGapsBetweenColumns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		heights []int32
	}{
		{"level", []int32{3, 3, 3, 3}},
		{"rising", []int32{1, 2, 3, 4}},
	} {
		w := columns(tc.heights...)
		top := tc.heights[len(tc.heights)-1]
		last := int32(3 * (len(tc.heights) - 1))
		for _, start := range []mgl32.Vec3{{3.5, 0, 0.5}, {4.5, 0, 1.5}, {3.3, 0, 1.6}, {4.7, 0, 2.1}, {3.5, 0, 0.3}} {
			start[1] = float32(tc.heights[0] + 1)
			r := newRig(t, w, start)
			goal := protocol.BlockPos{3, top + 1, last + 1}
			lowest := r.Pose().Feet.Y()
			r.onTick = func() { lowest = min(lowest, r.Pose().Feet.Y()) }
			st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 600)
			if st != Done || err != nil || lowest < float32(tc.heights[0]+1)-0.01 {
				t.Errorf("%s from %v: status %v, err %v, at %v, lowest %v", tc.name, start, st, err, r.Pose().Feet, lowest)
				continue
			}
			near(t, r, goal, 0.8)
		}
	}
}

func TestNavigateTurnsACornerIntoALeap(t *testing.T) {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 16, 23)
	w.fill("dirt", 3, 1, 0, 3, 3, 4)
	w.fill("dirt", 4, 1, 4, 6, 3, 4)
	w.fill("dirt", 8, 1, 4, 10, 3, 4)
	w.fill("dirt", 2, 1, 0, 2, 2, 0)
	w.fill("dirt", 1, 1, 0, 1, 1, 0)
	for _, z := range []float32{0, 3, 4} {
		r := newRig(t, w, feetAt(3, 4, z))
		goal := protocol.BlockPos{10, 4, 4}
		if st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 600); st != Done || err != nil || r.Pose().Feet.Y() < 3.99 {
			t.Errorf("from z %v: status %v, err %v, at %v", z, st, err, r.Pose().Feet)
		}
	}
}

// Two platforms four up, one gap apart, width cells wide about x 10.
func platforms(width int32) simWorld {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 16, 23)
	w.fill("dirt", 10-width/2, 1, 2, 10+width/2, 3, 6)
	w.fill("dirt", 10-width/2, 1, 8, 10+width/2, 3, 12)
	w.fill("dirt", 11+width/2, 1, 2, 11+width/2, 2, 2)
	w.fill("dirt", 12+width/2, 1, 2, 12+width/2, 1, 2)
	return w
}

func TestANavigatorInterruptedInALeapFliesOn(t *testing.T) {
	t.Parallel()
	for n := 1; n < 60; n++ {
		w := platforms(3)
		r := newRig(t, w, feetAt(10, 4, 3))
		nav := NewNavigate(w, r.self, protocol.BlockPos{10, 4, 10}, 0.8).(*Navigate)
		ticks, lowest := 0, float32(4)
		r.onTick = func() {
			lowest = min(lowest, r.Pose().Feet.Y())
			if ticks++; ticks == n {
				nav.Resume()
			}
		}
		if st, err := r.run(nav, 600); st != Done || lowest < 3.99 {
			t.Errorf("interrupted at tick %d: status %v, err %v, lowest %v, at %v", n, st, err, lowest, r.Pose().Feet)
		}
	}
}

func TestNavigateLeapsAlongANarrowLedgeFromAnywhereOnIt(t *testing.T) {
	t.Parallel()
	for x := float32(10.05); x <= 10.96; x += 0.15 {
		for z := float32(4.5); z <= 7.25; z += 0.25 {
			w := platforms(1)
			// Ledges one wide in open ground, over the gap's floor.
			r := newRig(t, w, mgl32.Vec3{x, 4, z})
			lowest := float32(4)
			r.onTick = func() { lowest = min(lowest, r.Pose().Feet.Y()) }
			goal := protocol.BlockPos{10, 4, 10}
			if st, err := r.run(NewNavigate(w, r.self, goal, 0.8), 600); st != Done || lowest < 3.99 {
				t.Errorf("from (%v, %v): status %v, err %v, lowest %v, at %v", x, z, st, err, lowest, r.Pose().Feet)
			}
		}
	}
}

// stepCourse is the drops course's jump steps: six columns, each a block higher
// than the last and a gap from it.
func stepCourse() simWorld {
	w := flatWorld(24)
	w.fill("air", 0, 1, 0, 23, 16, 23)
	for k := int32(0); k < 6; k++ {
		w.fill("stone", 3+3*k, 1, 10, 4+3*k, 1+k, 12)
	}
	return w
}

// A retreat that turns the unit round in mid-air, then hands it back, must
// never leave it where it cannot finish.
func TestARetreatOutOfALeapNeverStrandsTheUnit(t *testing.T) {
	t.Parallel()
	trench := func() simWorld {
		w := flatWorld(24)
		w.fill("air", 0, 1, 0, 23, 16, 23)
		w.fill("dirt", 0, 1, 2, 23, 3, 6)
		w.fill("dirt", 0, 1, 8, 23, 3, 12)
		// Steps out of the trench, lower than the ledges so none bridges it.
		w.fill("dirt", 16, 1, 7, 16, 1, 7)
		w.fill("dirt", 17, 1, 7, 17, 2, 7)
		return w
	}
	for _, tc := range []struct {
		name  string
		w     func() simWorld
		start mgl32.Vec3
		goal  protocol.BlockPos
	}{
		{"trench with stairs", trench, feetAt(10, 4, 3), protocol.BlockPos{10, 4, 10}},
		{"step course", stepCourse, feetAt(1, 1, 11), protocol.BlockPos{12, 5, 11}},
	} {
		for n := 1; n <= 44; n++ {
			r := newRig(t, tc.w(), tc.start)
			nav := NewNavigate(r.world, r.self, tc.goal, 0.8).(*Navigate)
			ticks := 0
			var run func() (Status, error)
			r.onTick = func() { ticks++ }
			run = func() (Status, error) {
				for i := 0; i < 1500; i++ {
					if ticks == n {
						for range 10 {
							if err := r.Tick(act.Input{Yaw: 180, Forward: 1}); err != nil {
								return Failed, err
							}
						}
						nav.Resume()
					}
					if st, err := nav.Step(context.Background(), r); st != Running {
						return st, err
					}
				}
				return Running, nil
			}
			if st, err := run(); st != Done {
				t.Errorf("%s, retreat at tick %d: status %v, err %v, at %v", tc.name, n, st, err, r.Pose().Feet)
			}
		}
	}
}

// A jump that cannot be made, though it looks as if it can, ends the walk with
// a reason rather than being tried until the falls add up.
func TestANavigatorGivesUpAJumpItKeepsMissing(t *testing.T) {
	w := stepCourse()
	// Only the body knows of the block over the second gap.
	body := stepCourse()
	body.fill("stone", 8, 5, 10, 8, 5, 12)
	feet := feetAt(1, 1, 11)
	r := newRig(t, w, feet)
	r.Actuator = act.New(r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(body))
	st, err := r.run(NewNavigate(w, r.self, protocol.BlockPos{9, 4, 11}, 0.8), 3000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "missed a jump 3 times") {
		t.Errorf("status %v, err %v, at %v", st, err, r.Pose().Feet)
	}
}

// A skill that drops its navigator when it resumes, or swaps it as its goal
// moves, must not drop the unit with it.
func TestASkillResumedInALeapStillLandsIt(t *testing.T) {
	t.Parallel()
	for n := 1; n < 60; n++ {
		w := platforms(3)
		r := newRig(t, w, feetAt(10, 4, 3))
		near := NewNear(w, r.self, protocol.BlockPos{10, 4, 11}, 3).(*Near)
		ticks, lowest := 0, float32(4)
		r.onTick = func() {
			lowest = min(lowest, r.Pose().Feet.Y())
			if ticks++; ticks == n {
				near.Resume()
			}
		}
		if st, err := r.run(near, 600); st != Done || lowest < 3.99 {
			t.Errorf("interrupted at tick %d: status %v, err %v, lowest %v, at %v", n, st, err, lowest, r.Pose().Feet)
		}
	}
}

// A skill may act in place when it resumes, so the jump is finished for it.
func TestFlyOnLandsALeapForASkillThatStandsStill(t *testing.T) {
	t.Parallel()
	flown := 0
	for n := 1; n < 60; n++ {
		w := platforms(3)
		r := newRig(t, w, feetAt(10, 4, 3))
		nav := NewNavigate(w, r.self, protocol.BlockPos{10, 4, 10}, 0.8)
		lowest := float32(4)
		r.onTick = func() { lowest = min(lowest, r.Pose().Feet.Y()) }
		for range n {
			if st, err := nav.Step(context.Background(), r); st != Running || err != nil {
				break
			}
		}
		for i := 0; i < holdTicks && FlyOn(r); i++ {
			flown++
		}
		for range 40 {
			p := r.Pose()
			if err := r.Tick(act.Input{Yaw: p.Yaw}); err != nil {
				t.Fatal(err)
			}
		}
		if lowest < 3.99 {
			t.Errorf("stopped at tick %d: lowest %v, at %v", n, lowest, r.Pose().Feet)
		}
	}
	if flown == 0 {
		t.Error("no interruption landed mid-jump")
	}
}

// Following swaps the navigator every few ticks, which must not reset the
// count of a jump that keeps being missed.
func TestAMissedLeapIsCountedAcrossNewNavigators(t *testing.T) {
	t.Parallel()
	w := stepCourse()
	body := stepCourse()
	body.fill("stone", 8, 5, 10, 8, 5, 12)
	feet := feetAt(1, 1, 11)
	r := newRig(t, w, feet)
	r.Actuator = act.New(r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(body))
	var nav Skill
	var err error
	for i := range 3000 {
		if i%10 == 0 {
			nav = NewNavigate(w, r.self, protocol.BlockPos{9, 4, 11}, 0.8)
		}
		var st Status
		if st, err = nav.Step(context.Background(), r); st != Running {
			break
		}
	}
	if err == nil || !strings.Contains(err.Error(), "missed a jump 3 times") {
		t.Errorf("err %v, at %v", err, r.Pose().Feet)
	}
}

// A skill may step its walk through a wrapper, which must not hide the jump.
func TestALeapWalkedThroughAWrapperSurvivesANewNavigator(t *testing.T) {
	t.Parallel()
	for n := 1; n < 60; n++ {
		w := platforms(3)
		r := newRig(t, w, feetAt(10, 4, 3))
		walk := func() Skill { return NewNavigate(w, r.self, protocol.BlockPos{10, 4, 10}, 0.8) }
		nav, lowest := walk(), float32(4)
		r.onTick = func() { lowest = min(lowest, r.Pose().Feet.Y()) }
		var st Status
		for i := 0; i < 600; i++ {
			if i == n {
				for FlyOn(r) {
				}
				nav = walk()
			}
			if st, _ = nav.Step(context.Background(), softStep{Actuator: r, world: w}); st != Running {
				break
			}
		}
		if st != Done || lowest < 3.99 {
			t.Errorf("interrupted at tick %d: status %v, lowest %v, at %v", n, st, lowest, r.Pose().Feet)
		}
	}
}

// A jump the unit did not get to finish was not missed.
func TestAServerMoveOrADeathForgetsTheLeap(t *testing.T) {
	for name, interrupt := range map[string]func(*rig){
		"death": func(r *rig) { r.Actuator.Died() },
		"teleport": func(r *rig) {
			r.Actuator.Apply(&packet.MovePlayer{EntityRuntimeID: 1, Position: mgl32.Vec3{10.5, 2.62, 4.5}, Mode: packet.MoveModeTeleport})
		},
	} {
		r := newRig(t, platforms(3), feetAt(10, 4, 3))
		j := r.Leap()
		j.Under, j.To, j.FromY = true, protocol.BlockPos{10, 4, 8}, 4
		interrupt(r)
		if j.Under || j.Fell || len(j.Missed) != 0 {
			t.Errorf("%s: record %+v", name, *j)
		}
	}
}
