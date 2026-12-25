package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestAPerchIsLoggedOncePerWarriorWithWhatItDidThere(t *testing.T) {
	r := newDragonWarrior(t, "vanguard", arena.Sub(mgl32.Vec3{12, 0, 0}), arena.Add(mgl32.Vec3{0, 20, 0}))
	fly(r, 0, 20, 20)
	r.moveTo(90, arena)
	r.run(200)
	if n := len(r.events("perch")); n != 0 {
		t.Fatalf("%d perch lines while the dragon still sits", n)
	}
	fly(r, 0, 40, 3)

	got := r.events("perch")
	if len(got) != 1 {
		t.Fatalf("%d perch lines, want 1: %v", len(got), got)
	}
	e := got[0]
	if s, ok := e["seconds"].(float64); !ok || s < 9 || s > 11 {
		t.Errorf("seconds = %v, want about 10", e["seconds"])
	}
	if s, ok := e["reach_seconds"].(float64); !ok || s <= 0 || s > 10 {
		t.Errorf("reach_seconds = %v", e["reach_seconds"])
	}
	if e["swings"].(uint64) == 0 || e["hits"] != uint64(0) {
		t.Errorf("swings %v, hits %v: want swings and no unanswered hit", e["swings"], e["hits"])
	}
	sum, _ := r.l.Stats()
	if s := sum.Total; s.PerchesSeen != 1 || s.PerchesReached != 1 || s.PerchesHit != 0 {
		t.Errorf("totals seen %d reached %d hit %d, want 1 1 0", s.PerchesSeen, s.PerchesReached, s.PerchesHit)
	}
}

func TestAPerchNeverReachedIsSeenOnly(t *testing.T) {
	r := newDragonWarrior(t, "striker", arena.Sub(mgl32.Vec3{20, 0, 0}), arena.Add(mgl32.Vec3{0, 30, 0}))
	r.run(perchStill + 100)
	fly(r, 0, 5, 30)

	got := r.events("perch")
	if len(got) != 1 {
		t.Fatalf("%d perch lines, want 1: %v", len(got), got)
	}
	if _, ok := got[0]["reach_seconds"]; ok {
		t.Errorf("reach_seconds on a perch out of reach: %v", got[0])
	}
	sum, _ := r.l.Stats()
	if s := sum.Total; s.PerchesSeen != 1 || s.PerchesReached != 0 {
		t.Errorf("totals seen %d reached %d, want 1 0", s.PerchesSeen, s.PerchesReached)
	}
}
