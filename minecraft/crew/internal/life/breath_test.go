package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (r *rig) breathe(id uint64, at mgl32.Vec3, radius float32) {
	r.l.Apply(&packet.AddActor{
		EntityUniqueID: int64(id), EntityRuntimeID: id, EntityType: cloudType, Position: at,
		EntityMetadata: protocol.EntityMetadata{protocol.EntityDataKeyDataRadius: radius},
	})
}

func TestWarriorsLeaveDragonBreath(t *testing.T) {
	for _, role := range []string{"vanguard", "striker", "ranger"} {
		t.Run(role, func(t *testing.T) {
			start := arena.Sub(mgl32.Vec3{8, 0, 0})
			r := newDragonWarrior(t, role, start, arena.Add(mgl32.Vec3{0, 3, 0}))
			r.breathe(91, start, 5)
			r.run(120)
			if d := horizontal(r.feet(), start); d < 5 {
				t.Errorf("still %.1f from the middle of a pool of radius 5", d)
			}
		})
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
