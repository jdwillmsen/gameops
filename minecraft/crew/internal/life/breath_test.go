package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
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

func TestACloudWithNoDragonIsNotBreath(t *testing.T) {
	r := newWarrior(t, "vanguard", arena)
	r.breathe(91, arena, 5)
	if got := r.l.breath(); got != nil {
		t.Errorf("breath = %v with no dragon about", got)
	}
}
