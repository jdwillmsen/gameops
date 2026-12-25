package life

import (
	"context"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const (
	cloudType = "minecraft:area_effect_cloud"
	// breathMargin is how far past a cloud's radius a body still touches it:
	// half a body and the slack of a pose a tick old.
	breathMargin = 0.5
	// breathSearch bounds the ground searched for a way out. The widest
	// cloud, a fireball's, has a radius of 6.
	breathSearch = 12
)

// cloud is a pool of dragon breath.
type cloud struct {
	at     mgl32.Vec3
	radius float64
}

// covers says whether a body with its feet here is in the pool.
func (c cloud) covers(feet mgl32.Vec3) bool {
	dy := float64(feet.Y() - c.at.Y())
	return horizontal(feet, c.at) < c.radius+breathMargin && dy > -2.5 && dy < 3
}

// breath is the dragon's breath lying about. Only a dragon's fight has it:
// without one, a lingering cloud is somebody's potion.
func (l *Life) breath() []cloud {
	var clouds []cloud
	dragon := false
	l.ents.Each(func(e belief.Entity) {
		switch {
		case name(e.Type) == "ender_dragon":
			dragon = true
		case e.Type == cloudType && e.Radius > 0:
			clouds = append(clouds, cloud{e.Pos, float64(e.Radius)})
		}
	})
	if !dragon {
		return nil
	}
	return clouds
}

func inBreath(clouds []cloud, feet mgl32.Vec3) bool {
	for _, c := range clouds {
		if c.covers(feet) {
			return true
		}
	}
	return false
}

// breathWorld shows the planner the pools as fire, so that it walks round
// them and, from inside one, takes the shortest way out.
type breathWorld struct {
	path.Blocks
	clouds []cloud
}

func (w breathWorld) Block(p protocol.BlockPos) (string, bool) {
	n, ok := w.Blocks.Block(p)
	if ok && n == "air" && inBreath(w.clouds, mgl32.Vec3{float32(p.X()) + 0.5, float32(p.Y()), float32(p.Z()) + 0.5}) {
		return "fire", true
	}
	return n, ok
}

// State keeps the store's shapes: without it stairs, slabs and ladders are
// planned as their defaults.
func (w breathWorld) State(p protocol.BlockPos) (string, map[string]any, bool) {
	if n, ok := w.Block(p); ok && n == "fire" {
		return n, nil, true
	}
	if s, ok := w.Blocks.(path.States); ok {
		return s.State(p)
	}
	n, ok := w.Block(p)
	return n, nil, ok
}

// escape is the ground a retreat is planned over. From inside a pool every way
// out crosses it, so there the pools cannot be walls.
func (l *Life) escape(p act.Pose) path.Blocks {
	clouds := l.breath()
	if inBreath(clouds, p.Feet) {
		return l.world
	}
	return l.ground(clouds)
}

// footing is the ground clear of whatever breath lies about now.
func (l *Life) footing() path.Blocks { return l.ground(l.breath()) }

// ground is the world a walk in this fight is planned over.
func (l *Life) ground(clouds []cloud) path.Blocks {
	if len(clouds) == 0 {
		return l.world
	}
	return breathWorld{l.world, clouds}
}

// leaveBreath walks a warrior out of dragon breath, which outranks a swing
// and a meal: nothing it wears stops the harm. A hold order keeps it put.
func (l *Life) leaveBreath(ctx context.Context, a skill.Actuator, s belief.Snapshot) (bool, error) {
	w := l.warrior
	p := a.Pose()
	clouds := l.breath()
	if w.hold || p.Gliding() || !inBreath(clouds, p.Feet) {
		w.boss.out = nil
		return false, nil
	}
	l.stopEating(a, s)
	w.healing = false
	l.cancelDraw(a)
	l.lowerShield(a)
	if w.boss.out == nil {
		goal, ok := l.clearCell(p, clouds)
		if !ok {
			return false, nil
		}
		w.boss.out = skill.NewNavigate(l.ground(clouds), l.self, goal, perchStand)
		// Walks planned before the pool landed may run through it.
		w.boss.walk, w.walk = nil, nil
		l.chase, l.flee = nil, nil
	}
	st, _ := w.boss.out.Step(ctx, a)
	if st == skill.Running {
		return true, nil
	}
	w.boss.out = nil
	return false, nil
}

// clearCell is the nearest ground to the unit that no pool covers, far enough
// out that a walk ending perchStand short of it is still clear.
func (l *Life) clearCell(p act.Pose, clouds []cloud) (protocol.BlockPos, bool) {
	world := l.ground(clouds)
	wide := make([]cloud, len(clouds))
	for i, c := range clouds {
		wide[i] = cloud{c.at, c.radius + perchStand}
	}
	at := cellOf(p.Feet)
	var best protocol.BlockPos
	nearest := math.MaxFloat64
	for dx := int32(-breathSearch); dx <= breathSearch; dx++ {
		for dz := int32(-breathSearch); dz <= breathSearch; dz++ {
			c, ok := cellAt(world, at.X()+dx, at.Z()+dz, at.Y())
			if !ok {
				continue
			}
			stand := mgl32.Vec3{float32(c.X()) + 0.5, float32(c.Y()), float32(c.Z()) + 0.5}
			if d := horizontal(p.Feet, stand); d < nearest && !inBreath(wide, stand) {
				best, nearest = c, d
			}
		}
	}
	return best, nearest < math.MaxFloat64
}
