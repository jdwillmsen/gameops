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
	if why := r.events("defend_left")[0]["reason"]; why != "no_way" {
		t.Fatalf("a walled-in zombie was left with %v", why)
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
	t.Parallel()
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
	t.Parallel()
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

// takenUpWithin steps until the zombie is gone after again.
func (r *rig) takenUpWithin(n int) bool {
	r.t.Helper()
	for range n {
		r.step()
		if m := r.l.unreached[50]; m == nil || m.tries < breakOffLimit {
			return true
		}
	}
	return false
}

func (r *rig) door() {
	for y := int32(1); y <= 2; y++ {
		delete(r.w.over, protocol.BlockPos{24, y, 20})
	}
}

func TestAWayThatStaysOpenIsBelievedOnceTheBackoffEnds(t *testing.T) {
	r := leftBehindWall(t)
	e, _ := r.l.ents.Get(50)
	r.door()
	if !r.takenUpWithin(2 * lookAgainEvery) {
		t.Fatal("the opened wall was not noticed")
	}
	// The fight it brought back fails too.
	r.seal()
	r.l.noteUnreached(r.a.Pose(), e)
	r.door()
	if r.takenUpWithin(retryAfter - 2*lookAgainEvery) {
		t.Error("believed again before the backoff ended")
	}
	if !r.takenUpWithin(4 * lookAgainEvery) {
		t.Error("a door left open was never believed again")
	}
}

func TestAMobThatWalkedOffAndCameBackIsTakenUpAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		via  []mgl32.Vec3
	}{
		{"out of range and back", []mgl32.Vec3{{32.5, 1, 20.5}, {24.5, 1, 20.5}}},
		{"nearer without leaving", []mgl32.Vec3{{20.5, 1, 24.5}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := stillRig(t)
			r.spawn(50, "minecraft:zombie", behindWall)
			e, _ := r.l.ents.Get(50)
			for range breakOffLimit {
				r.l.noteUnreached(r.a.Pose(), e)
			}
			for _, at := range tc.via {
				r.moveTo(50, at)
				r.run(2 * lookAgainEvery)
			}
			if r.times("defend_started") == 0 {
				t.Error("a zombie in the open is still left alone")
			}
		})
	}
}

// crowd puts n sealed zombies where the unit can see but never reach them.
func (r *rig) crowd(n int) {
	r.seal()
	for i := range n {
		r.spawn(uint64(100+i), "minecraft:zombie", behindWall)
	}
}

func TestMoreMobsThanFightsAreRememberedDoNotBringTheLoopBack(t *testing.T) {
	t.Parallel()
	r := stillRig(t)
	r.crowd(maxIgnored + 1)
	r.run(3 * (maxIgnored + 1) * (ignoreTicks + graceTicks) / 4)
	engaged := 0
	for range 3 * ignoreTicks {
		if r.step() {
			engaged++
		}
	}
	if engaged > 0 {
		t.Errorf("engaged for %d ticks with %d sealed zombies", engaged, maxIgnored+1)
	}
}

func TestACrowdBehindAWallIsSearchedForOneMobAtATime(t *testing.T) {
	t.Parallel()
	const n = 32
	r := stillRig(t)
	r.crowd(n)
	r.run(n * breakOffLimit * (ignoreTicks + graceTicks) / 4)
	seen := map[uint64]bool{}
	for range 30 * n {
		r.step()
		started := 0
		for id, m := range r.l.unreached {
			if m.looked == r.l.tick {
				started++
				seen[id] = true
			}
		}
		if started > 1 {
			t.Fatalf("%d searches started in one tick", started)
		}
	}
	if len(seen) != n {
		t.Errorf("looked again at %d of %d mobs", len(seen), n)
	}
}

// failed counts breakOffLimit failed fights against a mob.
func (r *rig) failed(id uint64) {
	e, _ := r.l.ents.Get(id)
	for range breakOffLimit {
		r.l.noteUnreached(r.a.Pose(), e)
	}
}

func TestAStrikeForgetsTheFailedTries(t *testing.T) {
	r := leftBehindWall(t)
	r.moveTo(50, r.feet().Add(mgl32.Vec3{2, 0, 0}))
	r.step()
	if len(r.out.attacks()) == 0 || r.l.unreached[50] != nil {
		t.Errorf("after a blow the unit still remembers %v", r.l.unreached[50])
	}
}

func TestADeathForgetsTheMobsLeftAlone(t *testing.T) {
	r := leftBehindWall(t)
	r.l.Reset()
	if len(r.l.unreached) != 0 || !r.step() {
		t.Error("a new life started with a mob already left alone")
	}
}

func TestAWarriorLeavesNoMobAlone(t *testing.T) {
	cfg := defaults
	cfg.Role = "vanguard"
	r := newRig(t, cfg, start)
	r.spawn(50, "minecraft:zombie", behindWall)
	r.failed(50)
	if len(r.l.unreached) != 0 {
		t.Error("a warrior counted the mob")
	}
}

func TestAWayThatOpensEndsTheIgnoreTimerToo(t *testing.T) {
	r := stillRig(t)
	r.seal()
	r.spawn(50, "minecraft:zombie", behindWall)
	for range breakOffLimit * (ignoreTicks + graceTicks) {
		r.step()
		if r.times("defend_left") > 0 {
			break
		}
	}
	r.door()
	if !r.takenUpWithin(2 * lookAgainEvery) {
		t.Fatal("the opened wall was not noticed")
	}
	r.step()
	if r.l.target.ID != 50 {
		t.Error("the way is open and the unit waits out its ignore timer")
	}
}

func TestABurningUnitDoesNotLogTheSameMobOverAndOver(t *testing.T) {
	t.Parallel()
	r := leftBehindWall(t)
	// Far enough apart for the unit to leave the mob again in between.
	const ticks = 12000
	for i := range ticks {
		if i%700 == 0 {
			r.hurt()
		}
		r.step()
	}
	for _, event := range []string{"defend_left", "defend_left_ended"} {
		if n := r.times(event); n > 1+ticks/leftLogEvery {
			t.Errorf("%s logged %d times in %d ticks", event, n, ticks)
		}
	}
}

func TestAFullMemoryForgetsOnlyTheFarthestMob(t *testing.T) {
	r := stillRig(t)
	for i := range maxUnreached {
		r.spawn(uint64(100+i), "minecraft:zombie", behindWall)
		r.failed(uint64(100 + i))
	}
	r.moveTo(100, mgl32.Vec3{35.5, 1, 20.5})
	r.spawn(50, "minecraft:zombie", behindWall)
	r.failed(50)
	if len(r.l.unreached) != maxUnreached || r.l.unreached[100] != nil || r.l.unreached[50] == nil {
		t.Errorf("remembers %d, the farthest %v, the newest %v", len(r.l.unreached), r.l.unreached[100], r.l.unreached[50])
	}
}
