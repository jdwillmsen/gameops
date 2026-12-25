package skill

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

var pitHome = protocol.BlockPos{34, 1, 6}

// pit is flat ground with a square hole in it, side cells wide, and the unit
// with cobblestone on its floor.
func pit(t *testing.T, depth, side int32) (simWorld, *rig, *scaffold.Journal) {
	t.Helper()
	w := flatWorld(40)
	w.fill("stone", 0, -depth, 0, 39, 0, 39)
	w.fill("air", 4, 1-depth, 4, 3+side, 0, 3+side)
	r := withPickaxe(newRig(t, w, mgl32.Vec3{4.5, float32(1 - depth), 4.5}))
	r.give(1, idCobblestone, 16)
	return w, r, emptyJournal(t)
}

func goHomeFrom(w simWorld, r *rig, j *scaffold.Journal) (Status, error) {
	return r.run(NewGoHome(w, r.self, pitHome, 2, WithScaffold(j)), 8000)
}

// near is home close enough to the pit for the cleanup to start by itself.
var nearHome = protocol.BlockPos{10, 1, 4}

func due(j *scaffold.Journal, r *rig) bool {
	f := r.Pose().Feet
	return j.Due(0, f.X(), f.Z())
}

var pits = []struct{ depth, side int32 }{{2, 1}, {2, 4}, {3, 1}, {3, 4}, {4, 4}, {6, 4}, {2, 10}, {3, 14}}

func TestGoHomePillarsOutOfAPitAndTheCleanupDoesNotGoBackIn(t *testing.T) {
	t.Parallel()
	for _, tc := range pits {
		t.Run(fmt.Sprintf("depth_%d_side_%d", tc.depth, tc.side), func(t *testing.T) {
			w, r, j := pit(t, tc.depth, tc.side)

			if st, err := r.run(NewGoHome(w, r.self, nearHome, 2, WithScaffold(j)), 8000); st != Done || err != nil {
				t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
			}
			placed := w.count("cobblestone")
			if placed == 0 || len(j.All(0)) != placed {
				t.Fatalf("%d blocks placed, %d recorded", placed, len(j.All(0)))
			}
			if !due(j, r) {
				t.Fatal("no cleanup due beside the pit")
			}
			home := cellOf(r.Pose().Feet)

			st, err := r.run(NewTeardown(w, r.self, j), 8000)

			if st != Done || err != nil || len(j.All(0)) != 0 {
				t.Errorf("cleanup %v, err %v, %d still recorded", st, err, len(j.All(0)))
			}
			if at := cellOf(r.Pose().Feet); at != home {
				t.Errorf("the cleanup left the unit at %v, not back at %v", at, home)
			}
			// From the rim a two-deep pit's pillar is all within reach.
			if n := w.count("cobblestone"); tc.depth == 2 && n != 0 {
				t.Errorf("%d of %d blocks left in the pit", n, placed)
			}
		})
	}
}

func TestAPillarLeftFarBehindDoesNotFetchTheUnitBackFromHome(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 3, 4)
	if st, err := goHomeFrom(w, r, j); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	at := r.Pose().Feet

	if due(j, r) {
		t.Error("a cleanup is due from home")
	}
	if st, err := r.run(NewTeardown(w, r.self, j), 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}

	if !AtHome(r.Pose().Feet, pitHome, 2) || len(j.All(0)) != 2 {
		t.Errorf("unit moved from %v to %v with %d recorded", at, r.Pose().Feet, len(j.All(0)))
	}
	if !j.Due(0, 4.5, 4.5) {
		t.Error("no cleanup due back beside the pit")
	}
}

func TestAUnitCarryingOnlyNetherrackClimbsOutAndTheRecordEmpties(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 4, 4)
	r.inv = [36]slotStack{}
	r.give(1, idNetherrack, 16)

	if st, err := r.run(NewGoHome(w, r.self, nearHome, 2, WithScaffold(j)), 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	st, err := r.run(NewTeardown(w, r.self, j), 8000)

	if st != Done || err != nil || len(j.All(0)) != 0 {
		t.Errorf("cleanup %v, err %v, %d still recorded", st, err, len(j.All(0)))
	}
}

// Pillaring is for holes in the land, never for getting past what was built.
func TestGoHomeBuildsNothingToGetPastWhatSomebodyBuilt(t *testing.T) {
	t.Parallel()
	pen := func(name string, height int32) simWorld {
		w := flatWorld(40)
		w.fill(name, 3, 1, 3, 9, height, 9)
		w.fill("air", 4, 1, 4, 8, height, 8)
		return w
	}
	// Ground blocks, two thick and two high on flat ground.
	yard := func(name string) simWorld {
		w := flatWorld(40)
		w.fill(name, 2, 1, 2, 10, 2, 10)
		w.fill("air", 4, 1, 4, 8, 2, 8)
		return w
	}
	rimFence := func() simWorld {
		w := flatWorld(40)
		w.fill("stone", 0, -2, 0, 39, 0, 39)
		w.fill("air", 4, -1, 4, 7, 0, 7)
		w.fill("oak_fence", 3, 1, 3, 8, 1, 8)
		w.fill("air", 4, 1, 4, 7, 1, 7)
		return w
	}
	inside, outside := mgl32.Vec3{5.5, 1, 5.5}, mgl32.Vec3{20.5, 1, 6.5}
	for name, tc := range map[string]struct {
		world simWorld
		from  mgl32.Vec3
		home  protocol.BlockPos
	}{
		"out of a fenced pen":      {pen("oak_fence", 1), inside, pitHome},
		"out of a walled base":     {pen("cobblestone", 2), inside, pitHome},
		"out of a glass room":      {pen("glass", 3), inside, pitHome},
		"out of a thin dirt wall":  {pen("dirt", 2), inside, pitHome},
		"out of a stone yard":      {yard("stone"), inside, pitHome},
		"out of a sandstone yard":  {yard("sandstone"), inside, pitHome},
		"out of a terracotta yard": {yard("red_terracotta"), inside, pitHome},
		"out of a dirt yard":       {yard("dirt"), inside, pitHome},
		"into a walled base":       {pen("cobblestone", 2), outside, protocol.BlockPos{6, 1, 6}},
		"into a fenced pen":        {pen("oak_fence", 1), outside, protocol.BlockPos{6, 1, 6}},
		"over a fence round a pit": {rimFence(), mgl32.Vec3{5.5, -1, 5.5}, pitHome},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, tc.world, tc.from)
			r.give(1, idCobblestone, 16)

			g := NewGoHome(tc.world, r.self, tc.home, 2, WithScaffold(emptyJournal(t)))
			// Walking at a wall can go on until the task times out, so this
			// watches what the unit does rather than waiting for it to give up.
			st := Running
			for i := 0; i < 600 && st == Running; i++ {
				st, _ = g.Step(context.Background(), r)
			}

			if st == Done || r.placed != 0 || r.jumps != 0 {
				t.Errorf("status %v after %d jumps and %d blocks, at %v", st, r.jumps, r.placed, r.Pose().Feet)
			}
		})
	}
}

func TestInterruptedClimbsDoNotSpendTheTrip(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 4, 4)
	g := NewGoHome(w, r.self, pitHome, 2, WithScaffold(j)).(*GoHome)
	for fights := 0; fights < pitClimbs+1; fights++ {
		for i := 0; g.exit.cl == nil; i++ {
			if st, err := g.Step(context.Background(), r); st != Running || i > 4000 {
				t.Fatalf("after %d fights: status %v, err %v", fights, st, err)
			}
		}
		g.Resume()
	}

	if st, err := r.run(g, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestGoHomeSaysWhyItCannotClimbOut(t *testing.T) {
	w, r, j := pit(t, 3, 4)
	r.give(1, idCobblestone, 0)

	st, err := goHomeFrom(w, r, j)

	if st != Failed || err == nil || !strings.Contains(err.Error(), "out of blocks") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestGoHomePlacesNothingWithNoRecordToPutItIn(t *testing.T) {
	w, r, _ := pit(t, 3, 4)

	st, _ := r.run(NewGoHome(w, r.self, pitHome, 2), 8000)

	if st != Failed || w.count("cobblestone") != 0 {
		t.Fatalf("status %v with %d blocks placed", st, w.count("cobblestone"))
	}
}

func TestAPitBesideASlopeIsStillAPit(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 3, 4)
	// West of the pit the land falls a block for each block, from its rim on.
	for i := int32(1); i <= 3; i++ {
		w.fill("air", 0, 1-i, 0, 3-i, 1-i, 39)
	}

	if st, err := goHomeFrom(w, r, j); st != Done || err != nil {
		t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
	}
}

func TestPillarsLeftBehindHaveTheirOwnCap(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 3, 4)
	for i := int32(0); i < scaffold.MaxAway; i++ {
		if err := j.AddAway(0, [3]int32{200 + i, 1, 200}, "cobblestone"); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.AddAway(0, [3]int32{300, 1, 300}, "cobblestone"); !errors.Is(err, scaffold.ErrAwayFull) {
		t.Errorf("err = %v, want ErrAwayFull", err)
	}
	if err := j.Add(0, [3]int32{1, 1, 1}, "netherrack"); err != nil {
		t.Errorf("work held up by pillars left behind: %v", err)
	}
	log := &capture{}

	st, err := r.run(NewGoHome(w, r.self, pitHome, 2, WithScaffold(j), WithLogger(log)), 8000)

	if st != Failed || !errors.Is(err, scaffold.ErrAwayFull) || r.placed != 0 || len(j.All(0)) != scaffold.MaxAway+1 {
		t.Errorf("status %v, err %v, %d placed, %d recorded", st, err, r.placed, len(j.All(0)))
	}
	if !slices.ContainsFunc(log.lines, func(l logLine) bool { return l.event == "climb_refused" }) {
		t.Error("the refusal was not logged")
	}
}

func TestAClimbInterruptedAfterABlockIsStillSpent(t *testing.T) {
	w, r, j := pit(t, 4, 4)
	g := NewGoHome(w, r.self, pitHome, 2, WithScaffold(j)).(*GoHome)
	for i := 0; g.exit.cl == nil || g.exit.cl.built == 0; i++ {
		if st, err := g.Step(context.Background(), r); st != Running || i > 4000 {
			t.Fatalf("status %v, err %v", st, err)
		}
	}

	g.Resume()

	if g.exit.climbs != 1 {
		t.Errorf("%d climbs counted, want the one that built", g.exit.climbs)
	}
}

func TestABlockedCleanupJudgesItsCellsAgain(t *testing.T) {
	w, r, j := pit(t, 3, 4)
	c := NewTeardown(w, r.self, j)
	c.leaves = map[protocol.BlockPos]bool{{1, 1, 1}: false}

	if _, err := c.blocked(r, act.Input{}); err != nil {
		t.Fatal(err)
	}

	if len(c.leaves) != 0 {
		t.Errorf("%d judgements kept", len(c.leaves))
	}
}

// In a wide pit the walk can stop mid-floor, where the nearest columns are all
// too far from a side to lead anywhere.
func TestGoHomeClimbsOutOfAWidePitFromAnywhereOnItsFloor(t *testing.T) {
	t.Parallel()
	for _, z := range []float32{5.5, 8.5, 11, 14.5} {
		w, _, j := pit(t, 3, 14)
		r := withPickaxe(newRig(t, w, mgl32.Vec3{4.5, -2, z}))
		r.give(1, idCobblestone, 16)

		if st, err := goHomeFrom(w, r, j); st != Done || err != nil {
			t.Errorf("from z %v: status %v, err %v, at %v", z, st, err, r.Pose().Feet)
		}
	}
}

// The walk can also give up on hops that finish and get no closer, which a pit
// has to be climbed out of all the same, and a sealed wall left standing.
func TestGivingUpOnHopsThatGainNothingClimbsOnlyOutOfAPit(t *testing.T) {
	t.Parallel()
	stuck := func(w simWorld, r *rig) (Status, error) {
		g := NewGoHome(w, r.self, pitHome, 2, WithScaffold(emptyJournal(t))).(*GoHome)
		// No hop from here can count as closer than this.
		g.nearest, g.measured, g.idleHops = 0.5, true, homeMaxHopFails-1
		return r.run(g, 8000)
	}
	t.Run("pit", func(t *testing.T) {
		w, r, _ := pit(t, 3, 14)

		if st, err := stuck(w, r); st != Done || err != nil || r.placed == 0 {
			t.Fatalf("status %v, err %v after %d blocks, at %v", st, err, r.placed, r.Pose().Feet)
		}
	})
	for _, name := range []string{"oak_fence", "cobblestone", "stone"} {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(40)
			w.fill(name, 3, 1, 3, 18, 2, 18)
			w.fill("air", 4, 1, 4, 17, 2, 17)
			r := newRig(t, w, mgl32.Vec3{4.5, 1, 6.5})
			r.give(1, idCobblestone, 16)

			st, err := stuck(w, r)

			if st != Failed || !errors.Is(err, errHomeStuck) || r.placed != 0 || r.jumps != 0 {
				t.Errorf("status %v, err %v after %d jumps and %d blocks", st, err, r.jumps, r.placed)
			}
		})
	}
}

func TestATripWithItsClimbsSpentStillSearchesTheLongWay(t *testing.T) {
	w, r, j := pit(t, 3, 4)
	g := NewGoHome(w, r.self, pitHome, 2, WithScaffold(j)).(*GoHome)
	g.exit.climbs = pitClimbs

	st, err := r.run(g, 8000)

	if st != Failed || !errors.Is(err, errHomeStuck) || !strings.Contains(err.Error(), "no way round") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := w.count("cobblestone"); n != 0 {
		t.Errorf("%d blocks placed", n)
	}
}
