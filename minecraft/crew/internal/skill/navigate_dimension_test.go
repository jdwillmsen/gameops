package skill

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// A goal is a place in one dimension: the same numbers in another are
// somewhere else, so the walk must end rather than head for them.
func TestNavigateFailsWhenTheUnitChangesDimension(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to int32
	}{
		{"End to Overworld", packet.DimensionEnd, packet.DimensionOverworld},
		{"Overworld to End", packet.DimensionOverworld, packet.DimensionEnd},
		{"Overworld to Nether", packet.DimensionOverworld, packet.DimensionNether},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := flatWorld(14)
			r := newRig(t, w, feetAt(1, 1, 1))
			eye := mgl32.Vec3{0, eyeHeight, 0}
			r.send(&packet.ChangeDimension{Dimension: tc.from, Position: feetAt(1, 1, 1).Add(eye)})
			nav := NewNavigate(w, r.self, protocol.BlockPos{11, 1, 11}, 0.8)
			if err := nav.Ready(r.self()); err != nil {
				t.Fatal(err)
			}
			if st, err := drive(r, nav, 5); st != Running {
				t.Fatalf("before the change: status %v, err %v", st, err)
			}
			r.send(&packet.ChangeDimension{Dimension: tc.to, Position: feetAt(1, 1, 1).Add(eye)})
			st, err := nav.Step(t.Context(), r)
			if st != Failed || err == nil || err.Error() != "the unit changed dimension" {
				t.Fatalf("status %v, err %v; want the walk to end for the change", st, err)
			}
		})
	}
}

// A fight can carry the unit through a portal, and the walk resumed after it
// still belongs to the dimension it started in.
func TestNavigateResumedInAnotherDimensionFails(t *testing.T) {
	w := flatWorld(14)
	r := newRig(t, w, feetAt(1, 1, 1))
	nav := NewNavigate(w, r.self, protocol.BlockPos{11, 1, 11}, 0.8)
	if err := nav.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := drive(r, nav, 5); st != Running {
		t.Fatalf("before the fight: status %v, err %v", st, err)
	}
	r.send(&packet.ChangeDimension{Dimension: packet.DimensionEnd, Position: feetAt(1, 1, 1).Add(mgl32.Vec3{0, eyeHeight, 0})})
	nav.(Resumer).Resume()
	st, err := nav.Step(t.Context(), r)
	if st != Failed || !errors.Is(err, errDimensionChanged) {
		t.Fatalf("status %v, err %v; want the walk to end for the change", st, err)
	}
}
