package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// onPortal is where the dragon sits on the test world's exit portal.
var onPortal = mgl32.Vec3{0.5, 3, 0.5}

// perchRig is a warrior this far from a portal at the origin, the dragon
// already in the sky above it.
func perchRig(t *testing.T, away float32) *rig {
	t.Helper()
	r := newDragonWarrior(t, "vanguard", mgl32.Vec3{0.5 + away, 1, 0.5}, onPortal.Add(mgl32.Vec3{0, 30, 0}))
	r.w.over[protocol.BlockPos{0, 0, 0}] = "minecraft:bedrock"
	r.moveTo(90, onPortal.Add(mgl32.Vec3{5, 30, 0}))
	r.run(2)
	return r
}

func depart(r *rig) {
	for i := range perchMerge + perchStill + 5 {
		r.moveTo(90, onPortal.Add(mgl32.Vec3{float32(i), 20, 0}))
		r.step()
	}
}

func onePerch(t *testing.T, r *rig) map[string]any {
	t.Helper()
	got := r.events("perch")
	if len(got) != 1 {
		t.Fatalf("%d perch lines, want 1: %v", len(got), got)
	}
	return got[0]
}

func totals(r *rig) FightStats {
	sum, _ := r.l.Stats()
	return sum.Total
}

func TestAPerchIsCountedAsItGoesAndLoggedOnce(t *testing.T) {
	r := perchRig(t, 12)
	r.moveTo(90, onPortal)
	r.run(200)
	if n := len(r.events("perch")); n != 0 {
		t.Fatalf("%d perch lines while the dragon still sits", n)
	}
	sum, _ := r.l.Stats()
	if s := sum.Total; s.PerchesSeen != 1 || s.PerchesReached != 1 || len(sum.Perches) != 1 || !sum.Perches[0].Portal || !sum.Perches[0].Reached {
		t.Fatalf("an open perch is served as %+v %+v", s, sum.Perches)
	}
	depart(r)

	e := onePerch(t, r)
	if s := e["seconds"].(float64); s < 9.5 || s > 10.5 {
		t.Errorf("seconds = %v, want about 10", s)
	}
	if e["portal"] != true || e["ended"] != perchMoved || e["height"] != 3.0 {
		t.Errorf("perch = %v", e)
	}
	if s, ok := e["reach_seconds"].(float64); !ok || s <= 0 || s > 10 {
		t.Errorf("reach_seconds = %v", e["reach_seconds"])
	}
	if e["swings"].(uint64) == 0 || e["hits"] != uint64(0) {
		t.Errorf("swings %v, hits %v", e["swings"], e["hits"])
	}
}

func TestAHitOnTheDragonIsCountedInItsPerch(t *testing.T) {
	r := perchRig(t, 3)
	r.moveTo(90, onPortal)
	for range 100 {
		r.step()
		r.l.Apply(&packet.ActorEvent{EntityRuntimeID: 90, EventType: packet.ActorEventHurt})
	}
	depart(r)
	e := onePerch(t, r)
	if e["hits"].(uint64) == 0 || totals(r).PerchesHit != 1 {
		t.Errorf("hits %v, perches hit %d", e["hits"], totals(r).PerchesHit)
	}
	if s := e["reach_seconds"].(float64); s >= 1 {
		t.Errorf("reach_seconds = %v for a warrior already in range", s)
	}
}

func TestAStopAwayFromThePortalIsCountedApart(t *testing.T) {
	r := perchRig(t, 12)
	r.moveTo(90, onPortal.Add(mgl32.Vec3{0, 30, 0}))
	r.run(100)
	depart(r)
	e := onePerch(t, r)
	if _, reached := e["reach_seconds"]; reached || e["portal"] != false {
		t.Errorf("perch = %v", e)
	}
	if s := totals(r); s.PerchesSeen != 0 || s.PerchesElsewhere != 1 {
		t.Errorf("seen %d, elsewhere %d, want 0 1", s.PerchesSeen, s.PerchesElsewhere)
	}
}

func TestANudgeOrABriefLossDoesNotSplitAPerch(t *testing.T) {
	r := perchRig(t, 12)
	r.moveTo(90, onPortal)
	r.run(60)
	r.moveTo(90, onPortal.Add(mgl32.Vec3{0.1, 0, 0}))
	r.run(30)
	r.l.Apply(&packet.RemoveActor{EntityUniqueID: 90})
	r.run(5)
	r.spawn(91, dragonType, onPortal)
	r.run(60)
	if s := totals(r); s.PerchesSeen != 1 {
		t.Fatalf("%d perches, want 1", s.PerchesSeen)
	}
	r.l.Apply(&packet.RemoveActor{EntityUniqueID: 91})
	r.run(perchMerge + perchStill + 5)
	if e := onePerch(t, r); e["ended"] != perchGone {
		t.Errorf("ended = %v, want gone", e["ended"])
	}
}

func TestResetClosesAnOpenPerch(t *testing.T) {
	r := perchRig(t, 12)
	r.moveTo(90, onPortal)
	r.run(60)
	r.l.Reset()
	if e := onePerch(t, r); e["ended"] != perchClosed {
		t.Errorf("ended = %v, want closed", e["ended"])
	}
}

func TestBreathUnderTheWarriorIsTimed(t *testing.T) {
	r := perchRig(t, 12)
	r.moveTo(90, onPortal)
	r.breathe(95, r.feet(), 4)
	r.run(perchStill + 1)
	depart(r)
	if s := onePerch(t, r)["breath_seconds"].(float64); s <= 0 {
		t.Errorf("breath_seconds = %v", s)
	}
}
