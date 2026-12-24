package act

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// lane is flat ground with a strip of one block under it, or filling the air
// over it.
func lane(name string, y int32) world {
	w := flat()
	w.names = map[protocol.BlockPos]string{}
	for z := int32(-1); z < 40; z++ {
		w.names[protocol.BlockPos{0, y, z}] = name
	}
	return w
}

// Each figure is the server's, read from its corrections on 1.26.60.6.
func TestSlowBlocksMoveAsTheServerMovesThem(t *testing.T) {
	for name, c := range map[string]struct {
		w           world
		step, carry float64
	}{
		"stone":       {lane("stone", -1), 0.21586, 0.11786},
		"soul sand":   {lane("soul_sand", -1), 0.11743, 0.06411},
		"honey block": {lane("honey_block", -1), 0.05929, 0.01794},
		"cobweb":      {lane("web", 0), 0.02450, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := Pose{Feet: mgl32.Vec3{0.5, 0, 0.5}, OnGround: true}
			before := p.Feet
			for range 30 {
				before = p.Feet
				p, _ = p.advance(1, false, false, c.w)
			}
			near(t, "step", float64(p.Feet[2]-before[2]), c.step, 2e-4)
			near(t, "carry", float64(p.Carry[1]), c.carry, 2e-4)
		})
	}
}

func TestSlowBlocksShortenAJump(t *testing.T) {
	for name, c := range map[string]struct {
		w    world
		rise []float64
	}{
		"honey block": {lane("honey_block", -1), []float64{0.2520, 0.4206, 0.5073}},
		"cobweb":      {lane("web", 0), []float64{0.0210, 0.0171, 0.0132}},
	} {
		t.Run(name, func(t *testing.T) {
			p := Pose{Feet: mgl32.Vec3{0.5, 0, 0.5}, OnGround: true}
			for i, want := range c.rise {
				p, _ = p.advance(0, i == 0, false, c.w)
				near(t, "height", float64(p.Feet[1]), want, 2e-4)
			}
		})
	}
}
