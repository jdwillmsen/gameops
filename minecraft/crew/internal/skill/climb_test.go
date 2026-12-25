package skill

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// held reports the unit where it started however it walks, as when the server
// keeps putting it back, while its momentum stays real.
type held struct {
	*rig
	at mgl32.Vec3
}

func (h held) Pose() act.Pose {
	p := h.rig.Pose()
	if p.OnGround {
		p.Feet = h.at
	}
	return p
}

func TestClimbStillJumpsWhenWalkingToTheCentreGetsNowhere(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	at := feetAt(25, 1, 3).Add(mgl32.Vec3{0.3, 0, 0})
	r := newRig(t, w, at)
	r.give(1, idCobblestone, 16)
	h := held{r, at}
	// A goal on a ledge in mid air, so the climb does not end before it starts.
	w[protocol.BlockPos{26, 3, 3}] = "stone"
	c := &climber{world: w, self: r.self, goal: protocol.BlockPos{26, 4, 3}}
	for i := 0; r.jumps == 0; i++ {
		if i > 1000 {
			t.Fatal("never jumped")
		}
		if _, err := c.step(h); err != nil {
			t.Fatalf("tick %d, after %d centring ticks: %v", i, c.centring, err)
		}
	}
}
