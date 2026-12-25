package skill

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

func TestAtHome(t *testing.T) {
	home := protocol.BlockPos{10, 64, 10}
	cases := []struct {
		name   string
		feet   [3]float32
		within float64
		want   bool
	}{
		{"on the cell", [3]float32{10.5, 64, 10.5}, 2, true},
		{"a block off", [3]float32{11.5, 64, 10.5}, 2, true},
		{"too far across", [3]float32{13.5, 64, 10.5}, 2, false},
		{"diagonal past the radius", [3]float32{12.5, 64, 12.5}, 2, false},
		{"one level up", [3]float32{10.5, 65, 10.5}, 2, true},
		{"on another level", [3]float32{10.5, 70, 10.5}, 2, false},
		{"in a pit below", [3]float32{10.5, 55, 10.5}, 2, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AtHome(c.feet, home, c.within); got != c.want {
				t.Errorf("AtHome = %v, want %v", got, c.want)
			}
		})
	}
}

func TestGoHomeIsDoneAtHome(t *testing.T) {
	r := newRig(t, flatWorld(12), feetAt(5, 1, 5))
	st, err := r.run(NewGoHome(r.world, r.self, protocol.BlockPos{5, 1, 6}, 2), 5)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestGoHomeWalksFarAcrossLoadedGroundInHops(t *testing.T) {
	w := flatWorld(120)
	r := newRig(t, w, feetAt(2, 1, 2))
	home := protocol.BlockPos{100, 1, 90}
	st, err := r.run(NewGoHome(r.world, r.self, home, 2), 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	near(t, r, home, 3)
}

// A unit that spawned with little of the world loaded waits for the rest and
// carries on, instead of giving the trip up.
func TestGoHomeWaitsForChunksToLoad(t *testing.T) {
	w := flatWorld(40)
	r := newRig(t, w, feetAt(2, 1, 2))
	loaded := false
	r.onTick = func() {
		if r.ticks >= 250 && !loaded {
			loaded = true
			w.platform(0, 119, 0, 119)
		}
	}
	home := protocol.BlockPos{100, 1, 90}
	st, err := r.run(NewGoHome(r.world, r.self, home, 2), 6000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if !loaded {
		t.Fatal("the world never grew, so nothing was waited for")
	}
	near(t, r, home, 3)
}

func TestGoHomeGivesUpWhenNoGroundEverLoads(t *testing.T) {
	r := newRig(t, flatWorld(12), feetAt(2, 1, 2))
	st, err := r.run(NewGoHome(r.world, r.self, protocol.BlockPos{300, 1, 300}, 2), 3000)
	if st != Failed || !errors.Is(err, errHomeNoGround) {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestGoHomeRefusesOtherDimensions(t *testing.T) {
	r := newRig(t, flatWorld(12), feetAt(2, 1, 2))
	s := r.self()
	s.Dimension = 1
	if err := NewGoHome(r.world, r.self, protocol.BlockPos{5, 1, 5}, 2).Ready(s); err == nil {
		t.Error("ready in the nether")
	}
}

func TestFindBedPrefersTheNearestBed(t *testing.T) {
	w := flatWorld(20)
	w[protocol.BlockPos{10, 1, 10}] = "red_bed"
	w[protocol.BlockPos{13, 1, 10}] = "blue_bed"
	w[protocol.BlockPos{9, 1, 9}] = "bedrock"
	r := newRig(t, w, feetAt(1, 1, 1))
	got, ok := FindBed(r.world, protocol.BlockPos{12, 1, 10})
	if !ok || got != (protocol.BlockPos{13, 1, 10}) {
		t.Errorf("FindBed = %v, %v; want the blue bed", got, ok)
	}
	if _, ok := FindBed(r.world, protocol.BlockPos{1, 1, 1}); ok {
		t.Error("found a bed where there is none")
	}
	if _, ok := FindBed(r.world, protocol.BlockPos{-500, 1, -500}); ok {
		t.Error("found a bed in unloaded ground")
	}
}

// A ledge in the home column far from the home cell's level is not home, so
// the trip does not end there.
func TestGoHomeDoesNotEndOnALedgeAboveTheHomeCell(t *testing.T) {
	w := flatWorld(30)
	// The home cell is a hole in the floor column; the nearest ground to it is
	// a ledge six levels up.
	home := protocol.BlockPos{20, 1, 20}
	w[protocol.BlockPos{20, 0, 20}] = "air"
	w[protocol.BlockPos{20, 6, 20}] = "stone"
	w[protocol.BlockPos{20, 7, 20}] = "air"
	w[protocol.BlockPos{20, 8, 20}] = "air"
	r := newRig(t, w, feetAt(2, 1, 2))
	g := NewGoHome(r.world, r.self, home, 2).(*GoHome)
	goal, final, ok := g.nextHop(r.Pose())
	if !ok {
		t.Fatal("no hop at all")
	}
	if !final || goal.Y() != home.Y() {
		t.Errorf("the hop is %v (final %v), want ground beside the home cell at its level", goal, final)
	}
}

func TestGoHomeNeverHopsToTheCellItStandsIn(t *testing.T) {
	r := newRig(t, flatWorld(30), feetAt(10, 1, 10))
	// Home is a diagonal step away and not at home yet (within 0.5 only), so a
	// short hop toward it rounds to the feet cell.
	g := NewGoHome(r.world, r.self, protocol.BlockPos{11, 1, 11}, 0.5).(*GoHome)
	for _, hf := range []int{0, 1, 2, 3, 4, 5} {
		g.hopFails = hf
		if goal, _, ok := g.nextHop(r.Pose()); ok && goal.X() == 10 && goal.Z() == 10 {
			t.Errorf("hopFails %d: hop to the feet cell %v", hf, goal)
		}
	}
}

// dig opens a shaft under the home cell and its neighbours, out to a radius.
func dig(w simWorld, home protocol.BlockPos, r int32) {
	for dx := -r; dx <= r; dx++ {
		for dz := -r; dz <= r; dz++ {
			w[protocol.BlockPos{home.X() + dx, home.Y() - 1, home.Z() + dz}] = "air"
		}
	}
}

func TestGoHomeEndsBesideAHomeCellWithNoFloor(t *testing.T) {
	w := flatWorld(40)
	home := protocol.BlockPos{20, 1, 20}
	dig(w, home, 2)
	r := newRig(t, w, feetAt(2, 1, 2))
	st, err := r.run(NewGoHome(r.world, r.self, home, 2), 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	near(t, r, home, 5)
}

func TestGoHomeSaysTheHomeCellHasNoFloor(t *testing.T) {
	w := flatWorld(40)
	home := protocol.BlockPos{20, 1, 20}
	dig(w, home, homeNear+1)
	r := newRig(t, w, feetAt(2, 1, 2))
	st, err := r.run(NewGoHome(r.world, r.self, home, 2), 3000)
	if st != Failed || !errors.Is(err, errHomeNoFloor) {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// Water across the whole straight line leaves no hop on it, though the way
// round is loaded.
func TestGoHomeStepsAsideWhenTheLineHasNoGround(t *testing.T) {
	w := flatWorld(120)
	for x := int32(14); x <= 50; x++ {
		for z := int32(0); z <= 14; z++ {
			w[protocol.BlockPos{x, 0, z}] = "water"
		}
	}
	r := newRig(t, w, feetAt(12, 1, 2))
	home := protocol.BlockPos{100, 1, 2}
	st, err := r.run(NewGoHome(r.world, r.self, home, 2), 6000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	near(t, r, home, 3)
}

// A ledge inside the hole is nearer than the rim and no way out of it, whether
// or not it is in the home column.
func TestGoHomeStandsOnTheRimNotALedgeInTheHole(t *testing.T) {
	for name, x := range map[string]int32{"in the home column": 20, "beside it": 21} {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(40)
			home := protocol.BlockPos{20, 1, 20}
			dig(w, home, 2)
			w[protocol.BlockPos{x, -3, 20}] = "stone"
			for y := int32(-2); y < 0; y++ {
				w[protocol.BlockPos{x, y, 20}] = "air"
			}
			r := newRig(t, w, feetAt(2, 1, 2))
			st, err := r.run(NewGoHome(r.world, r.self, home, 2), 2000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			if y := r.Pose().Feet.Y(); y < float32(home.Y()-homeStandDrop) {
				t.Errorf("ended at height %v, down the hole under %v", y, home)
			}
		})
	}
}

// A home walled in on every side cannot be reached, and the short hops along
// its wall that do end must not keep the trip alive.
func TestGoHomeGivesUpAtASealedPen(t *testing.T) {
	for _, z := range []int32{2, 6, 10, 14} {
		w := flatWorld(24)
		w.fill("oak_fence", 3, 1, 3, 9, 1, 3)
		w.fill("oak_fence", 3, 1, 9, 9, 1, 9)
		w.fill("oak_fence", 3, 1, 3, 3, 1, 9)
		w.fill("oak_fence", 9, 1, 3, 9, 1, 9)
		r := newRig(t, w, feetAt(20, 1, float32(z)))
		st, err := r.run(NewGoHome(r.world, r.self, protocol.BlockPos{6, 1, 6}, 2), 2000)
		if st != Failed || !errors.Is(err, errHomeStuck) {
			t.Errorf("from z=%d: status %v, err %v; want it to give up", z, st, err)
		}
	}
}

// A detour takes the unit further from home for a long stretch. That happens
// inside a hop, so it must not count against the trip.
func TestGoHomeFinishesALongDetour(t *testing.T) {
	cases := []struct {
		name  string
		build func(simWorld)
		home  protocol.BlockPos
	}{
		{"a long wall with a gap at its end", func(w simWorld) {
			w.fill("stone", 80, 1, 60, 80, 3, 140)
		}, protocol.BlockPos{20, 1, 100}},
		{"a base open on the far side", func(w simWorld) {
			w.fill("stone", 60, 1, 80, 60, 3, 120)
			w.fill("stone", 35, 1, 80, 60, 3, 80)
			w.fill("stone", 35, 1, 120, 60, 3, 120)
		}, protocol.BlockPos{45, 1, 100}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := flatWorld(200)
			c.build(w)
			r := newRig(t, w, feetAt(190, 1, 100))
			st, err := r.run(NewGoHome(r.world, r.self, c.home, 2), 4000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v", st, err)
			}
			near(t, r, c.home, 3)
		})
	}
}

// A unit that dies on the way comes back far behind where it had got to, and
// nothing tells the trip to start its count again.
func TestGoHomeCountsAfreshAfterARespawnFarAway(t *testing.T) {
	g := &GoHome{home: protocol.BlockPos{0, 1, 0}}
	at := func(x float32) bool { return g.headway(act.Pose{Feet: feetAt(x, 1, 0)}) }
	at(33)
	for hop := range 2 * homeMaxHopFails {
		if x := float32(270 - 8*hop); !at(x) {
			t.Fatalf("gave up at %v on the way back", x)
		}
	}
}

func TestGoHomeCountsIdleWalksOnTheHomeColumn(t *testing.T) {
	g := &GoHome{home: protocol.BlockPos{0, 1, 0}}
	for range homeMaxHopFails + 1 {
		if !g.headway(act.Pose{Feet: feetAt(0, 9, 0)}) {
			return
		}
	}
	t.Error("never gave up, standing on the home column above home")
}
