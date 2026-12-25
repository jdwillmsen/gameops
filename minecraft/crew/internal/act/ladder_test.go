package act

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// atLadder is the z at which a unit walking south is stopped by the panel of
// ladderColumn.
const atLadder = 3.8125 - halfWidth

func rise(a *Actuator, in Input) float64 {
	from := a.Pose().Feet.Y()
	_ = a.Tick(in)
	return float64(a.Pose().Feet.Y() - from)
}

func knocked(a *Actuator, v mgl32.Vec3) {
	a.Apply(&packet.SetActorMotion{EntityRuntimeID: 7, Velocity: v})
}

func TestAKnockOnALadderMovesAtItsOwnSpeed(t *testing.T) {
	for _, vy := range []float32{0.4, 0.9} {
		a, _ := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, atLadder}, OnGround: true})
		for range 3 {
			_ = a.Tick(Input{Forward: 1})
		}
		knocked(a, mgl32.Vec3{0, vy, 0.4})
		near(t, "rise on the knock", rise(a, Input{Forward: 1}), float64(vy), 1e-4)
		near(t, "rise after it", rise(a, Input{Forward: 1}), ladderClimb, 1e-4)
	}
}

func TestAKnockOnTheTickThatFirstPushesKeepsItsSpeed(t *testing.T) {
	a, _ := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, atLadder - 0.02}, OnGround: true})
	knocked(a, mgl32.Vec3{0, 0.9, 0.4})
	near(t, "rise on the knock", rise(a, Input{Forward: 1}), 0.9, 1e-4)
	near(t, "rise after it", rise(a, Input{Forward: 1}), ladderClimb, 1e-4)
}

func TestAUnitSettingOffBesideALadderClimbsOnTheTickAfter(t *testing.T) {
	a, _ := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, atLadder - 0.02}, OnGround: true})
	near(t, "first rise", rise(a, Input{Forward: 1}), 0, 1e-4)
	near(t, "second rise", rise(a, Input{Forward: 1}), ladderClimb, 1e-4)
}

// The server climbs rather than jumps on a ladder, on the takeoff tick too.
func TestAJumpOnTheTickThatFirstPushesClimbsInstead(t *testing.T) {
	a, _ := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, atLadder - 0.02}, OnGround: true})
	near(t, "rise", rise(a, Input{Forward: 1, Jump: true}), ladderClimb, 1e-4)
	near(t, "rise after it", rise(a, Input{Forward: 1}), ladderClimb, 1e-4)
}

func TestAStepOnALadderIsHeldToTheCreep(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, 3.2}, Carry: mgl32.Vec2{0.4, 0}})
	_ = a.Tick(Input{})
	near(t, "sideways step", float64(a.Pose().Feet.X()-0.5), 0.15, 1e-4)
}

// A diagonal walk that steps up and is still stopped by a wall has pushed into
// something, but the step is the move it made.
func TestAStepUpAgainstAWallOnALadderIsNotAClimb(t *testing.T) {
	w := ladderColumn(0)
	w[protocol.BlockPos{0, 0, 4}] = cell{"stone_slab", map[string]any{"minecraft:vertical_half": "bottom"}}
	w[protocol.BlockPos{0, 0, 3}] = cell{"ladder", map[string]any{"facing_direction": int32(5)}}
	// The wall is one high, so nothing overhangs the step.
	for z := int32(2); z < 6; z++ {
		w[protocol.BlockPos{1, 0, z}] = cell{"stone", nil}
	}
	// Already moving, which is what would let the ladder take this very tick.
	p := Pose{Feet: mgl32.Vec3{0.69, 0, 3.65}, OnGround: true, Yaw: -45, Carry: mgl32.Vec2{0.012, 0.012}}
	next, info := p.advance(1, false, false, w)
	if !info.stepUp || !next.pushed {
		t.Fatalf("stepUp %v pushed %v at %v, want a step up into the wall", info.stepUp, next.pushed, next.Feet)
	}
	if next.Feet.Y() != 0.5 || !next.OnGround {
		t.Errorf("pose = %v on ground %v, want standing on the slab", next.Feet, next.OnGround)
	}
}

func TestAKnockDoesNotOutlastTheWalkItWasTakenIn(t *testing.T) {
	thrown := func(w Solid) *Actuator {
		a, _ := newAct(w, Pose{Feet: mgl32.Vec3{0.5, 0, 0.5}, OnGround: true})
		knocked(a, mgl32.Vec3{0, 0.4, 0.1})
		return a
	}
	for name, step := range map[string]func() *Actuator{
		"into water": func() *Actuator {
			a := thrown(lake{})
			_ = a.Tick(Input{})
			return a
		},
		"into a seat": func() *Actuator {
			a := thrown(flat())
			a.SetVehicle(func() int64 { return 9 })
			_ = a.Tick(Input{})
			return a
		},
		"into a glide": func() *Actuator {
			a := thrown(flat())
			a.pose, _ = a.pose.glide(a.solid)
			return a
		},
	} {
		if p := step().Pose(); p.launched || p.thrown {
			t.Errorf("%s: launched %v thrown %v, want the knock over", name, p.launched, p.thrown)
		}
	}
}
