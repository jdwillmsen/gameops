package skill

import (
	"context"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// behindAWall is ground where the way from west to east goes round a wall
// long enough that planning it takes several ticks.
func behindAWall() simWorld {
	w := flatWorld(80)
	w.fill("stone", 30, 1, 15, 30, 3, 65)
	return w
}

var (
	westOfWall = protocol.BlockPos{20, 1, 40}
	eastOfWall = protocol.BlockPos{40, 1, 40}
)

// put moves the unit as a server correction does, resuming nothing.
func put(r *rig, x, y, z float32) {
	r.Actuator.Apply(&packet.MovePlayer{EntityRuntimeID: 1, Position: mgl32.Vec3{x, y + 1.62, z}, Mode: packet.MoveModeTeleport})
}

// A plan is walked in a straight line to its first cell, so one searched from
// where the unit no longer is would cross whatever lies between.
func TestAUnitMovedWhilePlanningPlansFromWhereItIs(t *testing.T) {
	t.Parallel()
	for name, hazard := range map[string]func(simWorld){
		"lava": func(w simWorld) { w.fill("lava", 14, 0, 30, 15, 0, 50) },
		"pit": func(w simWorld) {
			w.fill("air", 14, -5, 30, 15, 0, 50)
			w.fill("stone", 14, -6, 30, 15, -6, 50)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := behindAWall()
			hazard(w)
			r := newRig(t, w, feetAt(20, 1, 40))
			n := newNavigator(w, eastOfWall, 0.8)
			if st, err := n.step(r); st != Running || n.planner == nil {
				t.Fatalf("status %v, err %v; want a plan still being searched", st, err)
			}
			put(r, 5.5, 1, 40.5)
			for range 2000 {
				st, err := n.step(r)
				p := r.Pose().Feet
				if p.Y() < 0.9 || p.X() >= 14 && p.X() < 16 && p.Z() >= 30 && p.Z() < 51 {
					t.Fatalf("walked back over the hazard, at %v", p)
				}
				if st == Done {
					return
				}
				if st != Running {
					t.Fatalf("status %v, err %v", st, err)
				}
			}
			t.Fatalf("never arrived, at %v", r.Pose().Feet)
		})
	}
}

func TestAUnitThatKeepsMovingStillGetsAPlan(t *testing.T) {
	t.Parallel()
	w := behindAWall()
	r := newRig(t, w, feetAt(20, 1, 40))
	n := newNavigator(w, eastOfWall, 0.8)
	for i := range 40 {
		put(r, 20.5, 1, 40.5+float32(i%2))
		if st, err := n.step(r); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
		if n.plan != nil {
			return
		}
	}
	t.Fatal("still planning after 40 ticks of being moved")
}

// penned is ground whose goal cells are fenced off. A unit off the middle of
// its cell searches twice before saying so, which outlasts a caller's beat.
func penned() simWorld {
	w := flatWorld(80)
	w.fill("oak_fence", 38, 1, 37, 44, 1, 37)
	w.fill("oak_fence", 38, 1, 45, 44, 1, 45)
	w.fill("oak_fence", 38, 1, 37, 38, 1, 45)
	w.fill("oak_fence", 44, 1, 37, 44, 1, 45)
	return w
}

func offCentre() mgl32.Vec3 { return mgl32.Vec3{20.9, 1, 40.9} }

// shuffled is one of two cells in the pen, by turns: a target that moves
// between cells without going anywhere.
func shuffled(tick int) mgl32.Vec3 { return feetAt(41, 1, 40+float32(2*((tick/10)%2))) }

// endsIn wants a caller that keeps redoing its walk to hear how one ended.
func endsIn(t *testing.T, step func(tick int) bool) {
	t.Helper()
	for i := range 100 {
		if step(i) {
			return
		}
	}
	t.Fatal("no walk ever finished being planned")
}

func TestEntityApproachHearsThatThereIsNoWay(t *testing.T) {
	t.Parallel()
	r := newRig(t, penned(), offCentre())
	u := &EntityUse{world: r.world}
	endsIn(t, func(i int) bool {
		u.tick++
		st, _ := u.approach(r, r.Pose(), belief.Entity{ID: 5, Pos: shuffled(i)})
		return st == Failed
	})
}

func TestTendReachHearsThatThereIsNoWay(t *testing.T) {
	t.Parallel()
	r := newRig(t, penned(), offCentre())
	tend := &Tend{world: r.world}
	endsIn(t, func(i int) bool {
		tend.tick++
		if _, _, err := tend.reach(r, belief.Entity{ID: 5, Pos: shuffled(i)}); err != nil {
			t.Fatal(err)
		}
		// Having heard, it tries the cell beside the animal.
		return tend.beside
	})
}

func TestPlayerWalkHearsThatThereIsNoWay(t *testing.T) {
	t.Parallel()
	r := newRig(t, penned(), offCentre())
	tick := 0
	self := func() belief.Snapshot {
		s := r.self()
		s.PositionKnown = true
		return s
	}
	sk := NewPlayerWalk(r.world, self, "alex", true, 64, 600, WithGuard(Guard{Each: func(f func(belief.Entity)) {
		f(belief.Entity{ID: 5, Type: "player", Player: true, Name: "Alex", Pos: shuffled(tick)})
	}})).(*PlayerWalk)
	endsIn(t, func(i int) bool {
		tick = i
		st, _ := sk.Step(context.Background(), r)
		return st == Failed || sk.fails > 0
	})
}

// Recover redoes its walk whenever the item drifts to another cell.
func TestRecoverKeepsItsWalkWhileADriftingItemsRouteIsPlanned(t *testing.T) {
	r := newRig(t, behindAWall(), feetAt(20, 1, 40))
	g := &ground{r: r}
	g.drop(feetAt(40, 1, 40), idOakLog, 1)
	s := NewRecover(r.world, r.self, g, feetAt(40, 1, 40), 0, 1).(*Recover)
	s.phase = rSweep
	if st, err := s.Step(context.Background(), r); st != Running || s.nav == nil || s.nav.planner == nil {
		t.Fatalf("status %v, err %v; want a plan still being searched", st, err)
	}
	nav := s.nav
	g.items[0].Pos = feetAt(40, 1, 42)
	if st, err := s.Step(context.Background(), r); st != Running || s.nav != nav {
		t.Fatalf("status %v, err %v, same walk %v; want the walk kept", st, err, s.nav == nav)
	}
}

// A walk still being planned is not held against a goal that is far off.
func TestAWalkIsNotHeldAgainstAGoalFarAway(t *testing.T) {
	w := behindAWall()
	r := newRig(t, w, feetAt(20, 1, 40))
	n := newNavigator(w, eastOfWall, 0.8)
	if _, err := n.step(r); err != nil {
		t.Fatal(err)
	}
	if !n.holds(protocol.BlockPos{40, 1, 42}) || n.holds(westOfWall) {
		t.Errorf("holds near %v, far %v; want true, false", n.holds(protocol.BlockPos{40, 1, 42}), n.holds(westOfWall))
	}
}

// A caller keeps a walk that ended, so one still held would leave the unit
// where it stopped while its target went elsewhere.
func TestAWalkThatEndedIsNotHeld(t *testing.T) {
	t.Parallel()
	near := protocol.BlockPos{40, 1, 45}
	finish := func(t *testing.T, n *navigator, r *rig, want Status) {
		t.Helper()
		for range 2000 {
			if st, err := n.step(r); st != Running {
				if st != want {
					t.Fatalf("status %v, err %v; want %v", st, err, want)
				}
				return
			}
		}
		t.Fatal("never ended")
	}
	for name, tc := range map[string]struct {
		world simWorld
		from  mgl32.Vec3
		end   Status
		early func(*rig)
	}{
		"walked there": {world: behindAWall(), from: feetAt(20, 1, 40), end: Done},
		"put there while planning": {world: behindAWall(), from: feetAt(20, 1, 40), end: Done,
			early: func(r *rig) { put(r, 40.5, 1, 40.5) }},
		"no way there": {world: penned(), from: offCentre(), end: Failed},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, tc.world, tc.from)
			goal := eastOfWall
			if tc.end == Failed {
				goal = protocol.BlockPos{41, 1, 41}
			}
			n := newNavigator(tc.world, goal, 0.8)
			if st, err := n.step(r); st != Running || !n.holds(goal) {
				t.Fatalf("status %v, err %v; want a slow plan, held", st, err)
			}
			if tc.early != nil {
				tc.early(r)
			}
			finish(t, n, r, tc.end)
			if n.holds(goal) || n.holds(near) {
				t.Errorf("an ended walk is still held")
			}
		})
	}
}
