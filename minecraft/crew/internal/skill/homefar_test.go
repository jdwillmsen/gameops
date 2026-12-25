package skill

import (
	"errors"
	"math"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// viewRadius is the chunk radius a working unit asks the server for.
const viewRadius = 8

// inView is what a unit has been told of a world: the columns that have come
// within its view distance, which it keeps.
type inView struct {
	w    simWorld
	seen map[[2]int32]bool
}

func (v *inView) Block(p protocol.BlockPos) (string, bool) {
	if !v.seen[[2]int32{p.X() >> 4, p.Z() >> 4}] {
		return "", false
	}
	return v.w.Block(p)
}

func (v *inView) look(at protocol.BlockPos) {
	cx, cz := at.X()>>4, at.Z()>>4
	for dx := int32(-viewRadius); dx <= viewRadius; dx++ {
		for dz := int32(-viewRadius); dz <= viewRadius; dz++ {
			if dx*dx+dz*dz <= viewRadius*viewRadius {
				v.seen[[2]int32{cx + dx, cz + dz}] = true
			}
		}
	}
}

// farTrip is a walk home by a unit that sees no further than its view
// distance.
type farTrip struct {
	r        *rig
	g        *GoHome
	view     *inView
	searches int
}

func newFarTrip(t *testing.T, w simWorld, unit, home protocol.BlockPos) *farTrip {
	t.Helper()
	r := newRig(t, w, feetAt(float32(unit.X()), 1, float32(unit.Z())))
	view := &inView{w: w, seen: map[[2]int32]bool{}}
	view.look(unit)
	r.onTick = func() { view.look(cellOf(r.Pose().Feet)) }
	return &farTrip{r: r, g: NewGoHome(view, r.self, home, 2).(*GoHome), view: view}
}

func (f *farTrip) run(t *testing.T, maxTicks int) (Status, error) {
	t.Helper()
	var last *path.Route
	for range maxTicks {
		st, err := f.g.Step(t.Context(), f.r)
		if f.g.route != nil && f.g.route.search != nil && f.g.route.search != last {
			last = f.g.route.search
			f.searches++
		}
		if st != Running {
			t.Logf("%d searches, %d ticks, at %v: %v", f.searches, f.r.ticks, cellOf(f.r.Pose().Feet), err)
			return st, err
		}
	}
	t.Fatalf("still running after %d ticks at %v, %d searches", maxTicks, f.r.Pose().Feet, f.searches)
	return Failed, nil
}

// wallWorld is flat ground 200 wide and long enough for a unit at x, with a
// wall across the middle of the way at wallX.
func wallWorld(x, wallX int32) simWorld {
	w := simWorld{}
	w.platform(0, x+130, 0, 199)
	w.fill("stone", wallX, 1, 40, wallX, 3, 160)
	return w
}

// A wall a hop's search cannot get round, met where home is not loaded yet.
func TestGoHomeGoesRoundALongWallWithHomeOutOfView(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name              string
		unit, wall, homeX int32
	}{
		{"160 blocks out", 190, 180, 30},
		{"270 blocks out", 290, 270, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := protocol.BlockPos{c.homeX, 1, 100}
			f := newFarTrip(t, wallWorld(c.unit, c.wall), protocol.BlockPos{c.unit, 1, 100}, home)
			if _, known := f.view.Block(home); known {
				t.Fatal("home is in view from the start")
			}
			st, err := f.run(t, 5000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			near(t, f.r, home, 3)
		})
	}
}

// The first way ahead runs into a pocket whose end is out of view until the
// unit is inside it.
func TestGoHomeBacksOutOfADeadEndThatLoadsLate(t *testing.T) {
	t.Parallel()
	w := wallWorld(390, 370)
	// Walls along both sides of the line home, closed at the far end, too far
	// back for an ordinary hop to plan the way out.
	w.fill("stone", 230, 1, 70, 280, 3, 70)
	w.fill("stone", 230, 1, 130, 280, 3, 130)
	w.fill("stone", 230, 1, 70, 230, 3, 130)
	home := protocol.BlockPos{20, 1, 100}
	f := newFarTrip(t, w, protocol.BlockPos{390, 1, 100}, home)
	if _, known := f.view.Block(protocol.BlockPos{230, 1, 100}); known {
		t.Fatal("the end of the pocket is in view from the start")
	}
	deepest := int32(390)
	tick := f.r.onTick
	f.r.onTick = func() {
		tick()
		if at := cellOf(f.r.Pose().Feet); at.Z() > 70 && at.Z() < 130 {
			deepest = min(deepest, at.X())
		}
	}
	st, err := f.run(t, 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if deepest > 245 {
		t.Fatalf("got no further into the pocket than x=%d, so it was never a dead end", deepest)
	}
	if f.searches != 2 {
		t.Errorf("%d searches, want one into the pocket and one out of it", f.searches)
	}
	near(t, f.r, home, 3)
}

// Water along the far edge of the view is not ground to search for.
func TestGoHomeSearchesForDryGroundAtTheEdgeOfView(t *testing.T) {
	t.Parallel()
	w := wallWorld(190, 180)
	w.fill("water", 0, 0, 80, 70, 0, 120)
	home := protocol.BlockPos{30, 1, 100}
	f := newFarTrip(t, w, protocol.BlockPos{190, 1, 100}, home)
	goals := f.g.frontier(protocol.BlockPos{190, 1, 100})
	if len(goals) == 0 {
		t.Fatal("no ground to search for")
	}
	for _, c := range goals {
		if below := w[protocol.BlockPos{c.X(), c.Y() - 1, c.Z()}]; below != "dirt" {
			t.Errorf("searching for %v, over %q", c, below)
		}
	}
}

// Ground in view that is only a lip over a drop is not ground to search for.
func TestGoHomeDoesNotSearchForTheEdgeOfADrop(t *testing.T) {
	t.Parallel()
	w := wallWorld(190, 180)
	// One block of floor in every three along the line, with nothing under the
	// rest.
	for x := int32(40); x < 150; x++ {
		if x%3 != 0 {
			for z := int32(0); z < 200; z++ {
				w[protocol.BlockPos{x, 0, z}] = "air"
			}
		}
	}
	f := newFarTrip(t, w, protocol.BlockPos{190, 1, 100}, protocol.BlockPos{30, 1, 100})
	for _, c := range f.g.frontier(protocol.BlockPos{190, 1, 100}) {
		if c.X() < 150 {
			t.Errorf("searching for %v, on a strip over a drop", c)
		}
	}
}

// A unit shut in gives up after a few searches, wherever home is.
func TestGoHomeGivesUpWalledInWithHomeOutOfView(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		half int32
	}{
		{"a small pen", 4},
		{"a yard 100 across", 50},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := simWorld{}
			w.platform(0, 309, 0, 199)
			w.fill("stone", 230-c.half, 1, 100-c.half, 230+c.half, 3, 100-c.half)
			w.fill("stone", 230-c.half, 1, 100+c.half, 230+c.half, 3, 100+c.half)
			w.fill("stone", 230-c.half, 1, 100-c.half, 230-c.half, 3, 100+c.half)
			w.fill("stone", 230+c.half, 1, 100-c.half, 230+c.half, 3, 100+c.half)
			f := newFarTrip(t, w, protocol.BlockPos{230, 1, 100}, protocol.BlockPos{20, 1, 100})
			st, err := f.run(t, 5000)
			if st != Failed || !errors.Is(err, errHomeStuck) {
				t.Fatalf("status %v, err %v; want it to give up", st, err)
			}
			// One for each line tried, and none again from where it stands.
			if f.searches > 3 {
				t.Errorf("%d searches, want at most 3", f.searches)
			}
		})
	}
}

// Another search is owed only to a unit that has got closer since the last, so
// one cannot walk back and forth between two places at the edge of its view.
func TestGoHomeSearchesAgainOnlyAfterGettingCloser(t *testing.T) {
	t.Parallel()
	f := newFarTrip(t, wallWorld(190, 180), protocol.BlockPos{190, 1, 100}, protocol.BlockPos{20, 1, 100})
	from := f.searchFrom
	if !from(190) {
		t.Fatal("no first search")
	}
	for _, x := range []int32{190, 250, 190 - homeStretchGain + 1} {
		if from(x) {
			t.Errorf("searched again from x=%d", x)
		}
	}
	if !from(190 - homeStretchGain) {
		t.Error("no search after getting closer")
	}
	f.g.stretches = homeMaxStretches
	if from(100) {
		t.Error("searched past the trip's limit")
	}
}

// ringOff shuts off the ground round a cell, so that no search gets to it.
func ringOff(w simWorld, x, z int32) {
	w.fill("stone", x-8, 1, z-8, x+8, 3, z-8)
	w.fill("stone", x-8, 1, z+8, x+8, 3, z+8)
	w.fill("stone", x-8, 1, z-8, x-8, 3, z+8)
	w.fill("stone", x+8, 1, z-8, x+8, 3, z+8)
}

// The ground a unit at the wall searches for, on the line home and 45 degrees
// to either side of it.
var (
	straightGoal = [2]int32{50, 100}
	lowGoal      = [2]int32{97, 15}
	highGoal     = [2]int32{94, 188}
)

// Where there is no way to the ground on the line home, the ground to a side of
// it is searched for instead.
func TestGoHomeSearchesToASideWhereTheLineHomeIsShut(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		shut     [][2]int32
		searches int
	}{
		{"the line", [][2]int32{straightGoal}, 2},
		{"the line and the high side", [][2]int32{straightGoal, highGoal}, 2},
		{"the line and the low side", [][2]int32{straightGoal, lowGoal}, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := wallWorld(190, 180)
			for _, at := range c.shut {
				ringOff(w, at[0], at[1])
			}
			home := protocol.BlockPos{30, 1, 100}
			f := newFarTrip(t, w, protocol.BlockPos{190, 1, 100}, home)
			st, err := f.run(t, 6000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			if f.searches != c.searches {
				t.Errorf("%d searches, want %d", f.searches, c.searches)
			}
			near(t, f.r, home, 3)
		})
	}
}

// A search to a side counts toward the trip's limit like any other.
func TestGoHomeSearchesToNoSideOnceItsSearchesAreSpent(t *testing.T) {
	t.Parallel()
	w := wallWorld(190, 180)
	ringOff(w, straightGoal[0], straightGoal[1])
	f := newFarTrip(t, w, protocol.BlockPos{190, 1, 100}, protocol.BlockPos{30, 1, 100})
	f.g.stretches, f.g.stretchFrom = homeMaxStretches-1, math.Inf(1)
	st, err := f.run(t, 6000)
	if st != Failed || !errors.Is(err, errHomeStuck) || f.searches != 1 {
		t.Fatalf("status %v, err %v, %d searches; want it to give up after one", st, err, f.searches)
	}
}

// Ground to a side of the line home can be barely any closer than the unit.
func TestGoHomeSearchesOnlyForGroundWellCloserToHome(t *testing.T) {
	w := simWorld{}
	w.platform(146, 218, 64, 136)
	unit, home := protocol.BlockPos{182, 1, 100}, protocol.BlockPos{30, 1, 100}
	f := newFarTrip(t, w, unit, home)
	goals := f.g.frontier(unit)
	if len(goals) == 0 {
		t.Fatal("no ground to search for")
	}
	for _, c := range goals {
		if gain := f.g.fromHome(unit) - f.g.fromHome(c); gain < homeStretchGain {
			t.Errorf("searching for %v, only %.0f closer", c, gain)
		}
	}
}

// searchFrom has the trip look for a long way from a spot on the line z=100.
func (f *farTrip) searchFrom(x int32) bool {
	f.g.route = nil
	return f.g.lookFurther(act.Pose{Feet: feetAt(float32(x), 1, 100)}, errHomeStuck)
}

// A fight can put the unit anywhere, so the trip counts its searches afresh.
func TestGoHomeSearchesAfreshAfterAFight(t *testing.T) {
	t.Parallel()
	f := newFarTrip(t, wallWorld(190, 180), protocol.BlockPos{190, 1, 100}, protocol.BlockPos{20, 1, 100})
	f.g.stretches, f.g.stretchFrom = homeMaxStretches, 0
	if f.searchFrom(190) {
		t.Fatal("searched past the trip's limit")
	}
	f.g.Resume()
	if !f.searchFrom(190) {
		t.Error("no search after a fight")
	}
}

// A unit that dies on the way comes back behind where it last searched from,
// and may meet the same wall again.
func TestGoHomeSearchesAgainAfterARespawnFarBack(t *testing.T) {
	t.Parallel()
	f := newFarTrip(t, wallWorld(190, 180), protocol.BlockPos{190, 1, 100}, protocol.BlockPos{20, 1, 100})
	hop := func(x int32) { f.g.headway(act.Pose{Feet: feetAt(float32(x), 1, 100)}) }
	if !f.searchFrom(190) {
		t.Fatal("no first search")
	}
	hop(130)
	hop(150)
	if f.searchFrom(190) {
		t.Fatal("searched again with no respawn and no ground gained")
	}
	hop(250)
	if !f.searchFrom(250) {
		t.Fatal("no search after a respawn far back")
	}
	if f.g.stretches != 2 {
		t.Errorf("%d searches counted, want both", f.g.stretches)
	}
	f.g.stretches = homeMaxStretches
	hop(130)
	hop(250)
	if f.searchFrom(250) {
		t.Error("a respawn gave the trip searches past its limit")
	}
}
