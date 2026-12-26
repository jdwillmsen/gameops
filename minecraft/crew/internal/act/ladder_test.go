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

// inCell is a z inside ladderColumn's cell with the body clear of the panel.
const inCell = 3.45

// What the server does with a jump held in a climbable cell the unit is not
// touching the side of: 0.2 a tick, from the ground and on up.
func TestAJumpHeldInAClimbableCellClimbs(t *testing.T) {
	vines := ladderColumn(12)
	for p := range vines {
		vines[p] = cell{"vine", nil}
	}
	for name, w := range map[string]shaped{"ladder": ladderColumn(12), "vine": vines} {
		t.Run(name, func(t *testing.T) {
			a, s := newAct(w, Pose{Feet: mgl32.Vec3{0.5, 0, inCell}, OnGround: true})
			for range 4 {
				near(t, "rise", rise(a, Input{Jump: true}), ladderClimb, 1e-4)
				if in := s.last(t).(*packet.PlayerAuthInput); !hasFlag(in, packet.InputFlagJumping) {
					t.Error("a climbing tick did not send the jump")
				}
			}
		})
	}
}

func TestAJumpTappedInALadderCellCarriesTheClimbNotAJump(t *testing.T) {
	a, s := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, inCell}, OnGround: true})
	near(t, "first rise", rise(a, Input{Jump: true}), ladderClimb, 1e-4)
	near(t, "second rise", rise(a, Input{}), 0.1176, 1e-4)
	if in := s.last(t).(*packet.PlayerAuthInput); hasFlag(in, packet.InputFlagJumping) {
		t.Error("the jump was still sent after the input was let go, which the server climbs on")
	}
	near(t, "third rise", rise(a, Input{}), 0.0368, 1e-4)
}

func TestAJumpHeldWhileFallingThroughALadderCellClimbs(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, inCell}})
	a.pose.OnGround, a.pose.vy = false, -ladderSlide
	near(t, "rise", rise(a, Input{Jump: true}), ladderClimb, 1e-4)
}

// The server climbs on any jump input inside the cell, so a jump that carries
// the unit in must stop sending it or be pulled up.
func TestAJumpIntoALadderCellStopsSendingTheJump(t *testing.T) {
	a, s := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, 2.9}, OnGround: true, Carry: mgl32.Vec2{0, 0.15}})
	_ = a.Tick(Input{Forward: 1, Jump: true})
	for i := range 3 {
		inside := a.Pose().Feet.Z() >= 3
		_ = a.Tick(Input{Forward: 1})
		if i > 0 && !inside {
			t.Fatalf("feet %v, want the jump to have reached the ladder's cell", a.Pose().Feet)
		}
		if inside && hasFlag(s.last(t).(*packet.PlayerAuthInput), packet.InputFlagJumping) {
			t.Errorf("tick %d sent the jump inside the ladder's cell", i)
		}
	}
}

func TestAStepOnALadderIsHeldToTheCreep(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, 3.2}, Carry: mgl32.Vec2{0.4, 0}})
	a.pose.climbed = true
	_ = a.Tick(Input{})
	near(t, "sideways step", float64(a.Pose().Feet.X()-0.5), 0.15, 1e-4)
}

// A unit arriving fast is not held on its first tick in the cell.
func TestAStepIntoALadderCellIsHeldFromTheSecondTickThere(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, 2.9}})
	a.pose.OnGround, a.pose.Carry = false, mgl32.Vec2{0, 0.2}
	step := func() float64 {
		from := a.Pose().Feet.Z()
		_ = a.Tick(Input{})
		return float64(a.Pose().Feet.Z() - from)
	}
	near(t, "step into the cell", step(), 0.2, 1e-4)
	near(t, "first step in it", step(), 0.2*airDrag, 1e-4)
	near(t, "second step in it", step(), ladderCreep, 1e-4)
}

func TestAClimbFromTheGroundSendsAJumpPressOnce(t *testing.T) {
	a, s := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, inCell}, OnGround: true})
	for i, pressed := range []bool{true, false} {
		_ = a.Tick(Input{Jump: true})
		in := s.last(t).(*packet.PlayerAuthInput)
		for _, f := range []int{packet.InputFlagStartJumping, packet.InputFlagJumpDown} {
			if hasFlag(in, f) != pressed {
				t.Errorf("tick %d: flag %d = %v, want %v", i, f, !pressed, pressed)
			}
		}
	}
}

func TestAClimbFromTheGroundSteersAsAGroundStep(t *testing.T) {
	a, _ := newAct(ladderColumn(12), Pose{Feet: mgl32.Vec3{0.5, 0, 3.2}, OnGround: true})
	_ = a.Tick(Input{Forward: 1, Jump: true})
	near(t, "first step", float64(a.Pose().Feet.Z()-3.2), walkAccel, 1e-4)
}

func TestAKnockUpwardsInALadderCellIsNotReplacedByAHeldJump(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, inCell}})
	a.pose.OnGround = false
	knocked(a, mgl32.Vec3{0, 0.9, 0})
	near(t, "rise on the knock", rise(a, Input{Jump: true}), 0.9, 1e-4)
}

// The server has been in the cell as long as the unit has, so a correction
// must not give the unit a second unlimited step.
func TestACorrectionOnALadderKeepsTheSidewaysLimit(t *testing.T) {
	a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, 3.2}})
	a.pose.OnGround = false
	_ = a.Tick(Input{})
	a.Apply(&packet.CorrectPlayerMovePrediction{
		Position: mgl32.Vec3{0.5, 20 + eyeHeight, 3.1},
		Delta:    mgl32.Vec3{0, -0.2, 0.4},
		Tick:     a.tick - 1,
	})
	_ = a.Tick(Input{})
	near(t, "sideways step", float64(a.Pose().Feet.Z()-3.1), ladderCreep, 1e-4)
}

func TestLeavingTheWalkForgetsTheLadderCell(t *testing.T) {
	for name, leave := range map[string]func(*Actuator){
		"into water": func(a *Actuator) {
			a.solid, a.pose.Feet = lake{}, mgl32.Vec3{0.5, 0, 0.5}
			_ = a.Tick(Input{})
		},
		"into a seat": func(a *Actuator) {
			a.SetVehicle(func() int64 { return 9 })
			_ = a.Tick(Input{})
		},
		"into a glide": func(a *Actuator) { a.pose, _ = a.pose.glide(a.solid) },
		"by dying":     func(a *Actuator) { a.Apply(&packet.Respawn{}) },
	} {
		a, _ := newAct(ladderColumn(30), Pose{Feet: mgl32.Vec3{0.5, 20, inCell}})
		a.pose.OnGround, a.pose.climbed = false, true
		leave(a)
		if a.Pose().climbed {
			t.Errorf("%s: the unit still counts itself on the ladder", name)
		}
	}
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
