package skill

import (
	"errors"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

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

// vineColumn is a vine from the floor up to top in the column a climber starts
// in, with the climber set to put one block under its feet there.
func vineColumn(t *testing.T, top int32) (simWorld, *rig, *climber) {
	t.Helper()
	w := mineWorld()
	w.fill("vine", 25, 1, 3, 25, top, 3)
	r := newRig(t, w, feetAt(25, 1, 3))
	c := &climber{world: w, self: r.self, goal: protocol.BlockPos{25, 2, 3}, block: "cobblestone", height: 1}
	return w, r, c
}

// stepClimb steps the climber until it finishes or fails.
func stepClimb(t *testing.T, r *rig, c *climber) (bool, error) {
	t.Helper()
	for range 1000 {
		if done, err := c.step(r); done || err != nil {
			return done, err
		}
	}
	t.Fatal("still climbing after 1000 ticks")
	return false, nil
}

func TestClimbInARoofedVineReportsNoHeadroom(t *testing.T) {
	t.Parallel()
	w, r, c := vineColumn(t, 2)
	w[protocol.BlockPos{25, 3, 3}] = "stone"
	r.give(1, idCobblestone, 16)
	log := &capture{}
	c.log = log
	if _, err := stepClimb(t, r, c); !errors.Is(err, errClimbNoHeadroom) {
		t.Fatalf("err = %v, want errClimbNoHeadroom", err)
	}
	if r.jumps != placeTries || !slices.ContainsFunc(log.lines, func(l logLine) bool { return l.event == "climb_place_failed" }) {
		t.Errorf("jumped %d times and logged %v, want %d tries and the failure logged", r.jumps, log.lines, placeTries)
	}
}

func TestClimbInATallVinePlacesAfterASlowHotbarMove(t *testing.T) {
	t.Parallel()
	w, r, c := vineColumn(t, 8)
	// The blocks start behind the hotbar, and the server is slow to move them.
	r.give(hotbarSlots, idCobblestone, 16)
	const slow = 20
	var move *packet.ItemStackRequest
	due := 0
	r.onWrite = func(pk packet.Packet) bool {
		p, ok := pk.(*packet.ItemStackRequest)
		if ok {
			move, due = p, r.ticks+slow
		}
		return ok
	}
	r.onTick = func() {
		if move != nil && r.ticks >= due {
			// The server took the request while the screen was open.
			open := r.inventoryOpen
			r.inventoryOpen = true
			r.onRequest(move)
			r.inventoryOpen, move = open, nil
		}
	}
	if done, err := stepClimb(t, r, c); !done || err != nil {
		t.Fatalf("done %v, err %v, at %v", done, err, r.Pose().Feet)
	}
	if w[protocol.BlockPos{25, 1, 3}] != "cobblestone" {
		t.Errorf("no block under the unit, at %v", r.Pose().Feet)
	}
}
