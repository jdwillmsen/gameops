package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var behindWall = mgl32.Vec3{25.5, 1, 20.5}

// stillRig has no idle walks, which would carry the unit out of range of
// what it is being tested against.
func stillRig(t *testing.T) *rig {
	t.Helper()
	cfg := defaults
	cfg.Wander = false
	return newRig(t, cfg, start)
}

// seal shuts the cell at x 25 in stone on every side.
func (r *rig) seal() {
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			for y := int32(1); y <= 3; y++ {
				if dx != 0 || dz != 0 || y == 3 {
					r.w.over[protocol.BlockPos{25 + dx, y, 20 + dz}] = "stone"
				}
			}
		}
	}
}

// leftBehindWall has the unit fail to get to a sealed zombie until it stops
// trying.
func leftBehindWall(t *testing.T) *rig {
	t.Helper()
	r := stillRig(t)
	r.seal()
	r.spawn(50, "minecraft:zombie", behindWall)
	r.run(breakOffLimit * (ignoreTicks + graceTicks))
	if n := r.times("defend_left"); n != 1 {
		t.Fatalf("logged defend_left %d times, want 1", n)
	}
	return r
}

// engagesWithin steps up to n ticks and says whether a new defence started.
func (r *rig) engagesWithin(n int) bool {
	r.t.Helper()
	before := r.times("defend_started")
	r.run(n)
	return r.times("defend_started") > before
}

func TestAMeleeMobThatCannotBeReachedIsNotFoughtForEver(t *testing.T) {
	r := leftBehindWall(t)
	if r.engagesWithin(20 * ignoreTicks) {
		t.Error("started on the walled-in zombie again")
	}
	if n := r.times("defend_started"); n != breakOffLimit {
		t.Errorf("%d defences, want %d", n, breakOffLimit)
	}
	if n := r.times("defend_left"); n != 1 {
		t.Errorf("logged defend_left %d times, want once", n)
	}
}

func TestAMobLeftAloneIsFoughtAtOnceWithinReach(t *testing.T) {
	r := leftBehindWall(t)
	r.moveTo(50, r.feet().Add(mgl32.Vec3{2, 0, 0}))
	if !r.step() || len(r.out.attacks()) == 0 {
		t.Error("the unit did not strike the zombie beside it")
	}
}

func TestAMobGivenUpOnOnceIsFoughtAtOnceWithinReach(t *testing.T) {
	r := stillRig(t)
	r.seal()
	r.spawn(50, "minecraft:zombie", behindWall)
	r.run(graceTicks + 5)
	r.moveTo(50, r.feet().Add(mgl32.Vec3{2, 0, 0}))
	if !r.step() {
		t.Error("the unit waited out its ignore timer with the zombie beside it")
	}
}

func TestAHitBringsBackAMobLeftAlone(t *testing.T) {
	r := leftBehindWall(t)
	r.hurt()
	if !r.step() {
		t.Error("the unit ignored the only thing that could have hit it")
	}
}

func TestDiggingAWayToAMobLeftAloneBringsTheFightBack(t *testing.T) {
	r := leftBehindWall(t)
	for y := int32(1); y <= 2; y++ {
		delete(r.w.over, protocol.BlockPos{24, y, 20})
	}
	if !r.engagesWithin(lookAgainEvery + 1) {
		t.Fatal("the wall came down and the zombie is still left alone")
	}
	r.run(60)
	if len(r.out.attacks()) == 0 {
		t.Error("never got to the zombie")
	}
}

func TestASecondMobIsFoughtWhileTheFirstIsLeftAlone(t *testing.T) {
	r := leftBehindWall(t)
	r.spawn(51, "minecraft:zombie", mgl32.Vec3{17.5, 1, 20.5})
	if !r.step() || r.l.target.ID != 51 {
		t.Fatalf("target %d, want the zombie that can be reached", r.l.target.ID)
	}
	r.run(40)
	if len(r.out.attacks()) == 0 {
		t.Error("never struck the second zombie")
	}
}

func TestAReusedIDIsNotLeftAlone(t *testing.T) {
	r := leftBehindWall(t)
	r.remove(50)
	r.run(1)
	r.spawn(50, "minecraft:husk", behindWall)
	if !r.step() {
		t.Error("a new mob inherited what the unit knew of the old one")
	}
}

func TestAMobWithAWayButAFailedWalkStaysLeftAlone(t *testing.T) {
	r := stillRig(t)
	r.spawn(50, "minecraft:zombie", behindWall)
	e, _ := r.l.ents.Get(50)
	for range breakOffLimit {
		r.l.noteUnreached(r.a.Pose(), e)
	}
	if r.engagesWithin(10 * lookAgainEvery) {
		t.Error("a way that was there all along counted as one that opened")
	}
}

func TestAMobDownAHoleTheUnitCouldNotLeaveIsLeftAloneUntilThereIsAWayBack(t *testing.T) {
	r := stillRig(t)
	r.trench(24, 27)
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{25.5, -2, 20.5})
	if r.run(20 * ignoreTicks); r.times("defend_started") != breakOffLimit {
		t.Fatalf("%d defences, want %d", r.times("defend_started"), breakOffLimit)
	}
	// Steps a block at a time down the near side of the pit.
	r.w.over[protocol.BlockPos{24, -2, 20}] = "stone"
	r.w.over[protocol.BlockPos{23, 0, 20}] = "air"
	if !r.engagesWithin(lookAgainEvery + 1) {
		t.Error("steps were built and the zombie is still left alone")
	}
}

func TestAWayThatOpensButCannotBeWalkedIsNotBelievedAgainAtOnce(t *testing.T) {
	r := leftBehindWall(t)
	e, _ := r.l.ents.Get(50)
	door := func() {
		for y := int32(1); y <= 2; y++ {
			delete(r.w.over, protocol.BlockPos{24, y, 20})
		}
	}
	door()
	r.l.tick += lookAgainEvery - r.l.tick%lookAgainEvery
	r.l.lookAgain(r.a.Pose())
	r.seal()
	// The fight it brought back fails too.
	r.l.noteUnreached(r.a.Pose(), e)
	door()
	if r.engagesWithin(retryAfter - lookAgainEvery) {
		t.Error("started again as soon as the way reappeared")
	}
}
