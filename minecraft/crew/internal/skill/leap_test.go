package skill

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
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
	return w
}

func TestNavigateLeapsGapsBetweenColumns(t *testing.T) {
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
	return w
}

func TestANavigatorInterruptedInALeapFliesOn(t *testing.T) {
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
