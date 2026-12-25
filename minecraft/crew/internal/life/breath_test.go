package life

import (
	"context"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

func (r *rig) breathe(id uint64, at mgl32.Vec3, radius float32) {
	r.l.Apply(&packet.AddActor{
		EntityUniqueID: int64(id), EntityRuntimeID: id, EntityType: cloudType, Position: at,
		EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyDataRadius: radius},
	})
}

func TestWarriorsLeaveDragonBreath(t *testing.T) {
	pool := arena.Sub(mgl32.Vec3{8, 0, 0})
	offsets := map[string]mgl32.Vec3{
		"middle": {}, "toward the dragon": {2, 0, 0}, "aside": {-3, 0, 1}, "near the edge": {0, 0, 4.5},
	}
	for _, role := range []string{"vanguard", "striker", "ranger"} {
		for where, off := range offsets {
			t.Run(role+" "+where, func(t *testing.T) {
				r := newDragonWarrior(t, role, pool.Add(off), arena.Add(mgl32.Vec3{0, 3, 0}))
				r.breathe(91, pool, 5)
				r.run(120)
				if inBreath(r.l.breath(), r.feet()) {
					t.Errorf("still in the pool, %.2f from its middle", horizontal(r.feet(), pool))
				}
			})
		}
	}
}

func TestWalksAreAimedClearOfTheBreath(t *testing.T) {
	r := newDragonWarrior(t, "vanguard", arena, arena.Add(mgl32.Vec3{0, 20, 0}))

	mob := arena.Add(mgl32.Vec3{6, 0, 0})
	r.breathe(91, mob, 0.5)
	cell, ok := r.l.standNear(cellOf(mob))
	if !ok || cell == cellOf(mob) {
		t.Errorf("standNear a mob in a small pool = %v, %v; want a cell beside it", cell, ok)
	}

	// The straight way from a threat lands in this pool.
	away := arena.Add(mgl32.Vec3{-8, 0, 0})
	r.breathe(92, away, 3)
	goal, ok := r.l.fleeGoal(r.a.Pose(), belief.Entity{Pos: arena.Add(mgl32.Vec3{2, 0, 0})}, 8)
	centre := mgl32.Vec3{float32(goal.X()) + 0.5, float32(goal.Y()), float32(goal.Z()) + 0.5}
	if !ok || inBreath(r.l.breath(), centre) {
		t.Errorf("fleeGoal = %v, %v; want ground clear of the pool", goal, ok)
	}
}

// A walk out ends perchStand short of its cell, which from near the middle of
// a small pool is still inside the margin unless the cell allows for it.
func TestAWalkOutOfTheBreathEndsClearOfTheMargin(t *testing.T) {
	pool := arena.Sub(mgl32.Vec3{8, 0, 0})
	r := newDragonWarrior(t, "vanguard", pool.Add(mgl32.Vec3{0.8, 0, 0}), arena.Add(mgl32.Vec3{0, 3, 0}))
	r.breathe(91, pool, 3)
	r.run(120)
	if inBreath(r.l.breath(), r.feet()) {
		t.Errorf("still in the pool, %.2f from its middle", horizontal(r.feet(), pool))
	}
}

func TestWarriorsReachThePerchRoundTheBreath(t *testing.T) {
	start := arena.Sub(mgl32.Vec3{20, 0, 0})
	r := newDragonWarrior(t, "vanguard", start, arena.Add(mgl32.Vec3{0, 3, 0}))
	pool := arena.Sub(mgl32.Vec3{9, 0, 0})
	r.breathe(91, pool, 4)
	for range 600 {
		r.step()
		if d := horizontal(r.feet(), pool); d < 4 {
			t.Fatalf("tick %d: walked into the pool, %.1f from its middle", r.ticks, d)
		}
	}
	if len(r.out.attacks()) == 0 {
		t.Errorf("never struck the perched dragon; stopped at %v", r.feet())
	}
}

func TestWalksGoRoundTheBreath(t *testing.T) {
	pool := start.Add(mgl32.Vec3{2, 0, 0})
	mob := belief.Entity{ID: 50, Type: "minecraft:enderman", Pos: start.Add(mgl32.Vec3{10, 0, 0})}
	leader := start.Add(mgl32.Vec3{12, 0, 0})
	cover := start.Add(mgl32.Vec3{4, 0, 0})
	for name, tc := range map[string]struct {
		setup  func(*rig)
		walk   func(*rig) error
		goal   mgl32.Vec3
		within float64
	}{
		"chase": {
			walk: func(r *rig) error { return r.l.approach(context.Background(), r.a, r.a.Pose(), mob) },
			goal: mob.Pos, within: 4,
		},
		"regroup": {
			setup: func(r *rig) {
				r.setSquad(t, &fakeSquad{leaderID: "crew-18", leader: leader, leaderOK: true})
			},
			walk: func(r *rig) error {
				return r.l.regroup(context.Background(), r.a, r.a.Pose(), r.tracker.Snapshot())
			},
			goal: leader, within: regroupWithin + 1,
		},
		"enderman cover": {
			setup: func(r *rig) {
				r.nook(24, 20, 24, 20)
				r.l.mode = modeFight
			},
			walk: func(r *rig) error {
				_, err := enderLowground{}.Engage(context.Background(), &Fight{
					Life:     r.l,
					Actuator: r.a,
					Pose:     r.a.Pose(),
					Target:   belief.Entity{ID: 50, Type: "minecraft:enderman", Pos: start.Add(mgl32.Vec3{8, 0, 0})},
					Snapshot: r.tracker.Snapshot(),
					Params:   tactics.Defaults(),
					Family:   tactics.FamilyEnderman,
				})
				return err
			},
			goal: cover, within: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newWarrior(t, "striker", start)
			r.spawn(90, dragonType, start.Add(mgl32.Vec3{0, 80, 30}))
			r.breathe(91, pool, 1)
			if tc.setup != nil {
				tc.setup(r)
			}
			for i := range 200 {
				if err := tc.walk(r); err != nil {
					t.Fatal(err)
				}
				if d := horizontal(r.feet(), pool); d < 1 {
					t.Fatalf("tick %d: walked into the pool, %.2f from its middle", i, d)
				}
			}
			if d := horizontal(r.feet(), tc.goal); d > tc.within {
				t.Errorf("stopped %.1f short of where it was going, at %v", d, r.feet())
			}
		})
	}
}

func TestAUnitInsideAPoolCanStillRetreat(t *testing.T) {
	r := newRig(t, defaults, start)
	r.spawn(90, dragonType, start.Add(mgl32.Vec3{0, 80, 30}))
	r.breathe(91, start, 4)
	threat := belief.Entity{Pos: start.Add(mgl32.Vec3{2, 0, 0})}
	if _, ok := r.l.fleeGoal(r.a.Pose(), threat, 8); !ok {
		t.Error("counts as cornered for standing in the breath")
	}
}

func TestACloudWithNoDragonIsNotBreath(t *testing.T) {
	r := newWarrior(t, "vanguard", arena)
	r.breathe(91, arena, 5)
	if got := r.l.breath(); got != nil {
		t.Errorf("breath = %v with no dragon about", got)
	}
}
