package life

import (
	"context"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// pennedRig is a unit off the middle of its cell, and a pen it cannot get
// into. It searches twice before saying so, which outlasts a chase's beat.
func pennedRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, defaults, mgl32.Vec3{20.9, 1, 40.9})
	r.w.size = 80
	for x := int32(38); x <= 44; x++ {
		for z := int32(37); z <= 45; z++ {
			if x == 38 || x == 44 || z == 37 || z == 45 {
				r.w.over[protocol.BlockPos{x, 1, z}] = "oak_fence"
			}
		}
	}
	return r
}

// shuffled is a mob that steps between two cells in the pen.
func shuffled(tick int) belief.Entity {
	return belief.Entity{ID: 5, Type: "minecraft:zombie", Pos: mgl32.Vec3{41.5, 1, 40.5 + float32(2*((tick/10)%2))}}
}

// endsIn wants a caller that keeps redoing its walk to hear how one ended.
func endsIn(t *testing.T, r *rig, step func(tick int) bool) {
	t.Helper()
	for i := range 100 {
		r.l.tick++
		if step(i) {
			return
		}
	}
	t.Fatal("no walk ever finished being planned")
}

func gaveUp(r *rig) bool { return r.l.endReason == endNoPath }

func TestApproachHearsThatThereIsNoWay(t *testing.T) {
	r := pennedRig(t)
	endsIn(t, r, func(i int) bool {
		if err := r.l.approach(context.Background(), r.a, r.a.Pose(), shuffled(i)); err != nil {
			t.Fatal(err)
		}
		return gaveUp(r)
	})
}

func TestWarriorApproachHearsThatThereIsNoWay(t *testing.T) {
	r := pennedRig(t)
	r.l.warrior = &warriorState{}
	endsIn(t, r, func(i int) bool {
		if err := r.l.warriorApproach(context.Background(), r.a, r.a.Pose(), shuffled(i)); err != nil {
			t.Fatal(err)
		}
		return gaveUp(r)
	})
}

// The brute's walk is redone on a beat whether or not its goal moved.
func TestBruteWalkHearsThatThereIsNoWay(t *testing.T) {
	r := pennedRig(t)
	f := &Fight{Life: r.l, Actuator: r.a}
	st := &bruteState{}
	endsIn(t, r, func(int) bool {
		_, err := bruteWalk(context.Background(), f, st, protocol.BlockPos{41, 1, 41})
		return err != nil
	})
}

// A walk can end while its plan is still being searched, the unit knocked or
// carried to the mob, and the mob then knocked off within what a walk is held
// against.
func TestAChaseThatArrivedFollowsAKnockedBackMob(t *testing.T) {
	for name, approach := range map[string]func(r *rig, e belief.Entity) error{
		"unit": func(r *rig, e belief.Entity) error {
			return r.l.approach(context.Background(), r.a, r.a.Pose(), e)
		},
		"warrior": func(r *rig, e belief.Entity) error {
			return r.l.warriorApproach(context.Background(), r.a, r.a.Pose(), e)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, defaults, mgl32.Vec3{20.5, 1, 40.5})
			r.w.size = 80
			r.l.warrior = &warriorState{}
			// The wall makes the way long enough to take several ticks to plan.
			for z := int32(15); z <= 65; z++ {
				for y := int32(1); y <= 3; y++ {
					r.w.over[protocol.BlockPos{30, y, z}] = "stone"
				}
			}
			mob := belief.Entity{ID: 5, Type: "minecraft:zombie", Pos: mgl32.Vec3{40.5, 1, 40.5}}
			step := func() {
				t.Helper()
				r.l.tick++
				if err := approach(r, mob); err != nil {
					t.Fatal(err)
				}
			}
			step()
			r.a.Apply(&packet.MovePlayer{EntityRuntimeID: 1, Position: mgl32.Vec3{40.5, 2.62, 40.5}, Mode: packet.MoveModeTeleport})
			step()
			mob.Pos = mgl32.Vec3{46.5, 1, 40.5}
			for range 200 {
				step()
				if horizontal(r.a.Pose().Feet, mob.Pos) <= 3 {
					return
				}
			}
			t.Fatalf("stands at %v, mob at %v", r.a.Pose().Feet, mob.Pos)
		})
	}
}
