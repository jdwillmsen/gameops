package life

import (
	"context"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// overADrop is a unit dry and off the ground with nothing to land on.
var overADrop = act.Pose{Feet: mgl32.Vec3{11.5, 5, 14.5}}

// swimming is a rig whose unit is in a pool, steering for its shore.
func swimming(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, defaults, mgl32.Vec3{14.5, -0.9, 14.5})
	r.flood(10, 10, 19, 19)
	r.run(3)
	if len(r.l.swim.route) == 0 {
		t.Fatal("no route to a shore")
	}
	return r
}

func TestAUnitStillInTheAirIsReleasedAfterTenTicks(t *testing.T) {
	r := swimming(t)
	wetAt := r.l.swim.wetAt
	for r.l.tick = wetAt + 1; r.l.tick < wetAt+10; r.l.tick++ {
		if !r.l.Swimming(overADrop) {
			t.Fatalf("released %d ticks out of the water, want the climb finished", r.l.tick-wetAt)
		}
	}
	if r.l.Swimming(overADrop) {
		t.Fatal("still held out of everything else ten ticks after leaving the water")
	}
}

func TestAUnitOutOfTheWaterIsReleasedAtOnce(t *testing.T) {
	for name, c := range map[string]func(r *rig) act.Pose{
		"landed": func(*rig) act.Pose {
			p := overADrop
			p.OnGround = true
			return p
		},
		"with no shore to steer for": func(r *rig) act.Pose {
			r.l.swim.route = nil
			return overADrop
		},
		"moved by the server": func(r *rig) act.Pose {
			r.l.Apply(&packet.MovePlayer{EntityRuntimeID: selfID, Mode: packet.MoveModeTeleport})
			return overADrop
		},
	} {
		r := swimming(t)
		p := c(r)
		r.l.tick++
		if r.l.Swimming(p) {
			t.Errorf("%s: still swimming", name)
		}
	}
}

func TestAShoreIsNeitherSoughtNorGivenUpFromTheAir(t *testing.T) {
	r := swimming(t)
	st := &r.l.swim
	goal, planAt := st.goal, st.planAt
	r.l.tick = st.wetAt + 9
	st.progressAt = r.l.tick - stallTicks
	st.bestDist, st.bestY = 0, 100
	a := act.New(r.out, selfID, overADrop, path.NewSolid(r.w))
	if !r.l.Swimming(a.Pose()) {
		t.Fatal("not swimming")
	}
	if err := r.l.Swim(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if st.planAt != planAt || len(st.route) == 0 {
		t.Errorf("planned again from the air: at %d, route %v", st.planAt, st.route)
	}
	if st.bad[goal] {
		t.Errorf("gave up on the shore %v from the air", goal)
	}
}

func TestOnlyTheUnitsOwnMoveForgetsItsShores(t *testing.T) {
	for name, c := range map[string]struct {
		id    uint64
		keeps bool
	}{
		"its own":        {selfID, false},
		"another entity": {selfID + 1, true},
	} {
		r := swimming(t)
		st := &r.l.swim
		given := column{3, 4}
		st.bad = map[column]bool{given: true}
		r.l.Apply(&packet.MovePlayer{EntityRuntimeID: c.id, Mode: packet.MoveModeTeleport})
		if !r.l.Swimming(r.a.Pose()) {
			t.Fatalf("%s: not in the water", name)
		}
		if got := len(st.route) > 0; got != c.keeps {
			t.Errorf("%s: route kept %v, want %v", name, got, c.keeps)
		}
		if got := st.bad[given]; got != c.keeps {
			t.Errorf("%s: shore still given up on %v, want %v", name, got, c.keeps)
		}
	}
}
