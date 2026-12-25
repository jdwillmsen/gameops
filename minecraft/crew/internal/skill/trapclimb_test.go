package skill

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

func emptyJournal(t *testing.T) *scaffold.Journal {
	t.Helper()
	j, err := scaffold.Open(filepath.Join(t.TempDir(), "unit.json"))
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld("test")
	return j
}

// pitShaft is a shaft unit at the bottom of a hole three deep, with blocks to
// climb with and no way to the entrance but up.
func pitShaft(t *testing.T, j *scaffold.Journal) (simWorld, *rig, Skill) {
	t.Helper()
	w := mineWorld()
	w.fill("air", 20, -2, 20, 20, 0, 20)
	r := withPickaxe(newRig(t, w, feetAt(20, -2, 20)))
	r.give(1, idCobblestone, 16)
	s, err := NewMineShaft(w, r.self, shaftSpec(2, 0, 0), WithScaffold(j))
	if err != nil {
		t.Fatal(err)
	}
	return w, r, s
}

func TestShaftStaysPutWhenNoHeightGivesAWayToTheEntrance(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	// The ground round the entrance is gone, leaving it on a stalk.
	w.fill("air", 7, -6, 7, 13, 0, 13)
	w.fill("stone", 10, -6, 10, 12, 0, 10)
	w[protocol.BlockPos{12, 0, 10}] = "air"
	r := shaftRig(t, w)
	r.give(1, idCobblestone, 16)

	st, err := r.run(newShaft(t, w, r, shaftSpec(2, 0, 0), nil), 8000)

	if st != Failed || err == nil || !strings.Contains(err.Error(), "from any height") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if y := r.Pose().Feet.Y(); y > 1.1 {
		t.Errorf("the unit ended at y %v, above the ground it stood on", y)
	}
	if r.jumps != 0 {
		t.Errorf("%d jumps, want no climb started", r.jumps)
	}
}

func TestShaftClimbsNoHigherThanTheRimAndTakesItsPillarDownLater(t *testing.T) {
	t.Parallel()
	j := emptyJournal(t)
	w, r, s := pitShaft(t, j)

	if st, err := r.run(s, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	// Two blocks leave a single step up to the ground.
	if got := len(j.Standing(0)); got != 2 {
		t.Fatalf("%d climb blocks recorded, want 2", got)
	}
	if st, err := r.run(NewTeardown(w, r.self, j), 8000); st != Done || err != nil {
		t.Fatalf("teardown: status %v, err %v", st, err)
	}
	// What is too deep to break from the rim is let go, not retried for ever.
	if n := len(j.Standing(0)); n != 0 {
		t.Errorf("%d blocks still recorded", n)
	}
	if y := r.Pose().Feet.Y(); y < 0.9 {
		t.Errorf("the cleanup took the unit down to y %v", y)
	}
	if n := w[protocol.BlockPos{20, 0, 20}]; n != "air" {
		t.Errorf("the pillar reaches the ground: %q", n)
	}
}

// A death, a reconnect or a new task all drop the skill and leave the record.
func TestUnitLeftOnTopOfItsTrapPillarComesDown(t *testing.T) {
	t.Parallel()
	j := emptyJournal(t)
	w, r, s := pitShaft(t, j)
	ms := s.(*MineShaft)
	for i := 0; ms.cl == nil || ms.cl.built < 2 || !r.Pose().OnGround; i++ {
		if i > 4000 {
			t.Fatal("never got two blocks up")
		}
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}

	if st, err := r.run(NewTeardown(w, r.self, j), 8000); st != Done || err != nil {
		t.Fatalf("teardown: status %v, err %v", st, err)
	}
	if y := r.Pose().Feet.Y(); y > -1.9 {
		t.Errorf("the unit is still up at y %v", y)
	}
	if n := len(j.Standing(0)); n != 0 {
		t.Errorf("%d blocks still recorded", n)
	}
	// By hand cobblestone takes longer than a break is waited on.
	if r.held != 0 {
		t.Errorf("holding slot %d, want the pickaxe", r.held)
	}
}

// The tower an unlucky unit is left on top of, taller than can be taken down
// from the ground.
func TestUnitOnATallPillarInTheOpenBreaksItDownUnderItself(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	j := emptyJournal(t)
	for y := int32(1); y <= climbMax; y++ {
		p := protocol.BlockPos{6, y, 6}
		w[p] = "cobblestone"
		if err := j.Add(0, [3]int32(p), "cobblestone"); err != nil {
			t.Fatal(err)
		}
	}
	r := withPickaxe(newRig(t, w, feetAt(6, climbMax+1, 6)))

	if st, err := r.run(NewTeardown(w, r.self, j), 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if y := r.Pose().Feet.Y(); y > 1.1 || w.count("cobblestone") != 0 {
		t.Errorf("unit at y %v with %d blocks standing", y, w.count("cobblestone"))
	}
}

// A unit that has just joined may be on its pillar before the chunk is.
func TestTeardownKeepsTheRecordOfAClimbItCannotSeeYet(t *testing.T) {
	t.Parallel()
	j := emptyJournal(t)
	for y := int32(1); y <= 3; y++ {
		if err := j.Add(0, [3]int32{6, y, 6}, "cobblestone"); err != nil {
			t.Fatal(err)
		}
	}
	w := simWorld{}
	r := newRig(t, w, feetAt(6, 4, 6))

	st, _ := r.run(NewTeardown(w, r.self, j), 4000)

	if n := len(j.Standing(0)); st != Failed || n != 3 {
		t.Errorf("status %v with %d still recorded, want the cleanup to fail and keep all 3", st, n)
	}
}

// A unit that has walked away from the pit it climbed out of must not drop back
// in to take the pillar down.
func TestCleanupBreaksAPitPillarFromTheRimAndStaysOut(t *testing.T) {
	t.Parallel()
	for _, depth := range []int32{2, 4} {
		w := flatWorld(24)
		w.fill("stone", 0, -depth, 0, 23, 0, 23)
		w.fill("air", 4, 1-depth, 4, 7, 0, 7)
		j := emptyJournal(t)
		for y := 1 - depth; y < 0; y++ {
			p := protocol.BlockPos{4, y, 4}
			w[p] = "cobblestone"
			if err := j.Add(0, [3]int32(p), "cobblestone"); err != nil {
				t.Fatal(err)
			}
		}
		r := withPickaxe(newRig(t, w, feetAt(12, 1, 4)))

		st, err := r.run(NewTeardown(w, r.self, j), 8000)

		if st != Done || err != nil || len(j.Standing(0)) != 0 {
			t.Errorf("depth %d: status %v, err %v, %d still recorded", depth, st, err, len(j.Standing(0)))
		}
		if y := r.Pose().Feet.Y(); y < 0.9 {
			t.Errorf("depth %d: the cleanup left the unit down at %v", depth, r.Pose().Feet)
		}
		if n := w.count("cobblestone"); depth == 2 && n != 0 {
			t.Errorf("%d blocks left in a shallow pit", n)
		}
	}
}

// Ground nobody recorded, as a ledge the unit walked up to, must not stop it
// going down to scaffolding it can walk away from.
func TestCleanupDropsFromHighGroundWhenTheWayOnIsOpen(t *testing.T) {
	t.Parallel()
	for _, height := range []int32{2, 3} {
		w := flatWorld(40)
		w.fill("stone", 0, 1, 0, 6, height, 39)
		j := emptyJournal(t)
		for y := int32(1); y <= 3; y++ {
			p := protocol.BlockPos{14, y, 4}
			w[p] = "netherrack"
			if err := j.Add(0, [3]int32(p), "netherrack"); err != nil {
				t.Fatal(err)
			}
		}
		r := withPickaxe(newRig(t, w, feetAt(3, float32(height)+1, 4)))

		st, err := r.run(NewTeardown(w, r.self, j), 8000)

		if st != Done || err != nil || w.count("netherrack") != 0 {
			t.Errorf("height %d: status %v, err %v, %d left", height, st, err, w.count("netherrack"))
		}
	}
}
