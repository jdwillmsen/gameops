package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

func playerAt(name string, x, z float32) belief.Entity {
	return belief.Entity{ID: 9, Type: "player", Player: true, Name: name, Pos: mgl32.Vec3{x, 64, z}}
}

// walkRig is a flat floor with one unit and whoever the test puts in view.
func walkRig(t *testing.T, follow bool, seconds int) (*rig, Skill, *[]belief.Entity, *int32) {
	t.Helper()
	floor := simWorld{}
	for x := int32(-4); x <= 40; x++ {
		for z := int32(-4); z <= 4; z++ {
			floor[protocol.BlockPos{x, 63, z}] = "stone"
			for y := int32(64); y <= 66; y++ {
				floor[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	r := newRig(t, floor, mgl32.Vec3{0.5, 64, 0.5})
	view := &[]belief.Entity{playerAt("Alex", 8.5, 0.5)}
	dim := new(int32)
	self := func() belief.Snapshot {
		s := r.self()
		s.Dimension, s.PositionKnown = *dim, true
		return s
	}
	sk := NewPlayerWalk(r.world, self, "alex", follow, 32, seconds, WithGuard(Guard{Each: func(f func(belief.Entity)) {
		for _, e := range *view {
			f(e)
		}
	}}))
	if err := sk.Ready(self()); err != nil {
		t.Fatal(err)
	}
	return r, sk, view, dim
}

// drive steps the skill until it ends or n ticks pass.
func drive(r *rig, sk Skill, n int) (Status, error) {
	for i := 0; i < n; i++ {
		st, err := sk.Step(context.Background(), r)
		if st != Running {
			return st, err
		}
	}
	return Running, nil
}

func TestComeStopsBesideThePlayer(t *testing.T) {
	r, sk, _, _ := walkRig(t, false, 30)
	st, err := drive(r, sk, 600)
	if st != Done || err != nil {
		t.Fatalf("status %v, %v", st, err)
	}
	if d := 8.5 - r.Pose().Feet.X(); d <= 0 || d > playerNear {
		t.Errorf("stopped %v short of the player", d)
	}
}

func TestFollowKeepsUpAndEndsOnTime(t *testing.T) {
	r, sk, view, _ := walkRig(t, true, 20)
	if st, err := drive(r, sk, 100); st != Running {
		t.Fatalf("ended early: %v, %v", st, err)
	}
	(*view)[0] = playerAt("Alex", 20.5, 0.5)
	if st, err := drive(r, sk, 150); st != Running {
		t.Fatalf("ended while following: %v, %v", st, err)
	}
	if x := r.Pose().Feet.X(); x < 17 {
		t.Errorf("unit at x %v did not follow the player", x)
	}
	if st, err := drive(r, sk, 400); st != Done || err != nil {
		t.Fatalf("status %v, %v, want done at max_seconds", st, err)
	}
}

func TestPlayerWalkStops(t *testing.T) {
	for name, c := range map[string]struct {
		change func(view *[]belief.Entity, dim *int32)
		want   error
	}{
		"out of sight": {func(v *[]belief.Entity, _ *int32) { *v = nil }, errPlayerGone},
		"too far":      {func(v *[]belief.Entity, _ *int32) { (*v)[0] = playerAt("Alex", 39.5, 0.5) }, errPlayerFar},
		"dimension":    {func(_ *[]belief.Entity, d *int32) { *d = 1 }, errDimensionChanged},
	} {
		r, sk, view, dim := walkRig(t, true, 60)
		if st, err := drive(r, sk, 20); st != Running {
			t.Fatalf("%s: ended early: %v, %v", name, st, err)
		}
		c.change(view, dim)
		before := r.Ticks()
		st, err := drive(r, sk, 5)
		if st != Failed || !errors.Is(err, c.want) {
			t.Errorf("%s: status %v, %v, want %v", name, st, err, c.want)
		}
		if r.Ticks() != before {
			t.Errorf("%s: kept walking", name)
		}
	}
}

func TestPlayerWalkIgnoresOthers(t *testing.T) {
	r, sk, view, _ := walkRig(t, false, 30)
	(*view)[0] = playerAt("Steve", 8.5, 0.5)
	if st, err := drive(r, sk, 5); st != Failed || !errors.Is(err, errPlayerGone) {
		t.Fatalf("status %v, %v", st, err)
	}
}
