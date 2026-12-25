package act

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The server drags a step by the footing it started on, so the step after a
// takeoff or a walk off a ledge has slowed as ground, and the step after a
// landing only as air.
func TestAStepIsDraggedByTheFootingItStartedOn(t *testing.T) {
	// A floor that ends one block on, over a floor two further down.
	ledge := world{floor: -3, extra: map[protocol.BlockPos]bool{}}
	for z := int32(-2); z <= 1; z++ {
		ledge.extra[protocol.BlockPos{0, -1, z}] = true
	}
	for name, c := range map[string]struct {
		w    world
		jump bool
		// turns says which tick starts in one state and ends in the other.
		turns func(before, after bool) bool
		drag  float64
	}{
		"takeoff":  {flat(), true, func(b, a bool) bool { return b && !a }, groundCarry},
		"walk off": {ledge, false, func(b, a bool) bool { return b && !a }, groundCarry},
		"landing":  {flat(), true, func(b, a bool) bool { return !b && a }, airDrag},
	} {
		t.Run(name, func(t *testing.T) {
			p := Pose{Feet: mgl32.Vec3{0.5, 0, 0.5}, OnGround: true}
			for i := range 40 {
				was, from := p.OnGround, p.Feet[2]
				p, _ = p.advance(1, c.jump && i == 5, false, c.w)
				if !c.turns(was, p.OnGround) {
					continue
				}
				step := float64(p.Feet[2] - from)
				accel := float64(airAccel)
				if p.OnGround {
					accel = walkAccel
				}
				from = p.Feet[2]
				p, _ = p.advance(1, false, false, c.w)
				near(t, "next step", float64(p.Feet[2]-from), step*c.drag+accel, 1e-4)
				return
			}
			t.Fatal("never turned")
		})
	}
}

// A unit thrown off the ground takes that first step as a ground step: the
// ground's acceleration, then the ground's drag.
func TestKnockbackFromTheGroundIsDraggedAsGround(t *testing.T) {
	for name, forward := range map[string]float32{"standing": 0, "walking": 1} {
		t.Run(name, func(t *testing.T) {
			a, s := newAct(flat(), Pose{OnGround: true})
			a.Apply(&packet.SetActorMotion{EntityRuntimeID: 7, Velocity: mgl32.Vec3{0, 0.4, 0.4}})
			_ = a.Tick(Input{Forward: forward})
			_ = a.Tick(Input{Forward: forward})
			sent := s.inputs(t)
			first := 0.4 + float64(walkAccel*forward)
			near(t, "first step", float64(sent[0].Delta.Z()), first, 1e-5)
			near(t, "first rise", float64(sent[0].Delta.Y()), 0.4, 1e-5)
			near(t, "second step", float64(sent[1].Delta.Z()), first*groundCarry+float64(airAccel*forward), 1e-5)
		})
	}
}

// The server's correction carries the velocity of the next step, with drag and
// gravity already in it.
func TestACorrectionInTheAirTakesTheServersDeltaAsTheNextStep(t *testing.T) {
	a, s := newAct(flat(), Pose{OnGround: true})
	_ = a.Tick(Input{Jump: true})
	a.Apply(&packet.CorrectPlayerMovePrediction{
		Position: mgl32.Vec3{0, 0.42 + eyeHeight, 0.3},
		Delta:    mgl32.Vec3{0, 0.3332, 0.2624},
		Tick:     s.inputs(t)[0].Tick,
	})
	_ = a.Tick(Input{})
	d := s.inputs(t)[1].Delta
	near(t, "next step z", float64(d.Z()), 0.2624, 1e-5)
	near(t, "next rise", float64(d.Y()), 0.3332, 1e-5)
}
