package skill

import (
	"fmt"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// ladderFacing is a wall h high whose face holds a ladder, turned so the wall
// lies each way in turn. a counts across the face and b towards the wall,
// both from the ladder's column.
type ladderFacing int32

func (f ladderFacing) at(a, b int32) (x, z int32) {
	switch f {
	case 2:
		return 10 + a, 10 + b
	case 3:
		return 10 + a, 10 - b
	case 4:
		return 10 + b, 10 + a
	}
	return 10 - b, 10 + a
}

func (f ladderFacing) cell(a, y, b int32) protocol.BlockPos {
	x, z := f.at(a, b)
	return protocol.BlockPos{x, y, z}
}

func (f ladderFacing) rig(t *testing.T, h int32, a, b float32) (*rig, stateSim) {
	t.Helper()
	w := flatWorld(22)
	w.fill("air", 0, 1, 0, 21, h+6, 21)
	for i := int32(-10); i <= 11; i++ {
		for j := int32(1); j <= 11; j++ {
			x, z := f.at(i, j)
			w.fill("dirt", x, 1, z, x, h, z)
		}
	}
	w.fill("ladder", 10, 1, 10, 10, h, 10)
	sw := stateSim{simWorld: w, props: func(n string) map[string]any {
		if n == "ladder" {
			return map[string]any{"facing_direction": int32(f)}
		}
		return map[string]any{}
	}}
	// a and b are offsets of the feet from the centre of the ladder's column.
	x0, z0 := f.at(0, 0)
	x1, z1 := f.at(1, 0)
	x2, z2 := f.at(0, 1)
	feet := mgl32.Vec3{
		float32(x0) + 0.5 + a*float32(x1-x0) + b*float32(x2-x0),
		float32(h + 1),
		float32(z0) + 0.5 + a*float32(z1-z0) + b*float32(z2-z0),
	}
	r := newRig(t, w, feet)
	r.Actuator = act.New(r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(sw))
	return r, sw
}

func TestNavigateComesDownFromAnywhereOnTheLedge(t *testing.T) {
	t.Parallel()
	for f := ladderFacing(2); f <= 5; f++ {
		for _, h := range []int32{1, 2, 4, 8, 16, 31} {
			t.Run(fmt.Sprintf("facing %d %d high", f, h), func(t *testing.T) {
				t.Parallel()
				// The goal is the ladder's foot, the cell before it, and well clear.
				for _, gb := range []int32{0, -1, -5} {
					var failed []string
					for _, a := range []float32{-4, -1, -0.4, 0, 0.3, 1, 4} {
						for _, b := range []float32{0.8, 1, 1.3, 2, 3, 5} {
							r, sw := f.rig(t, h, a, b)
							goal := f.cell(0, 1, gb)
							if st, err := r.run(NewNavigate(sw, r.self, goal, 0.8), 1500); st != Done {
								failed = append(failed, fmt.Sprintf("(%v,%v) %v at %v", a, b, err, r.Pose().Feet))
							}
						}
					}
					if len(failed) > 0 {
						t.Errorf("facing %d, %d high, goal %d: %d failed, first %s", f, h, gb, len(failed), failed[0])
					}
				}
			})
		}
	}
}

func TestANavigatorInterruptedOnTheWayDownALadderArrives(t *testing.T) {
	t.Parallel()
	for f := ladderFacing(2); f <= 5; f++ {
		for _, b := range []float32{1, 3} {
			t.Run(fmt.Sprintf("facing %d from %v back", f, b), func(t *testing.T) {
				t.Parallel()
				var failed []string
				for n := 1; n < 140; n++ {
					r, sw := f.rig(t, 8, 0, b)
					nav := NewNavigate(sw, r.self, f.cell(0, 1, -3), 0.8).(*Navigate)
					ticks := 0
					r.onTick = func() {
						if ticks++; ticks == n {
							nav.Resume()
						}
					}
					if st, err := r.run(nav, 1500); st != Done {
						failed = append(failed, fmt.Sprintf("tick %d: %v at %v", n, err, r.Pose().Feet))
					}
				}
				if len(failed) > 0 {
					t.Errorf("facing %d from %v back: %d failed, first %s", f, b, len(failed), failed[0])
				}
			})
		}
	}
}
