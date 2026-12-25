package skill

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// A placement walks to the target, puts the block there and reads the
// confirmation back from the world.
func TestPlaceBlockWalksPlacesAndConfirms(t *testing.T) {
	w := flatWorld(12)
	r := newRig(t, w, feetAt(1, 1, 2))
	r.give(3, idCobblestone, 8)
	target := protocol.BlockPos{7, 1, 7}
	st, err := r.run(NewPlaceBlock(w, r.self, target, "cobblestone"), 400)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if name, _ := w[target]; name != "cobblestone" {
		t.Errorf("target holds %q", name)
	}
	if got := r.have("cobblestone"); got != 7 {
		t.Errorf("cobblestone left = %d, want 7", got)
	}
	if r.placed != 1 {
		t.Errorf("placed %d blocks, want 1", r.placed)
	}
}

// A server that silently drops the placement is retried exactly once, then
// the skill fails without touching the world.
func TestPlaceBlockRetriesOnceWhenTheServerStaysSilent(t *testing.T) {
	w := flatWorld(12)
	r := newRig(t, w, feetAt(1, 1, 2))
	// The rig's server places dirt and cobblestone only, and never says why.
	r.give(3, idOakLog, 8)
	target := protocol.BlockPos{7, 1, 7}
	st, err := r.run(NewPlaceBlock(w, r.self, target, "oak_log"), 600)
	if st != Failed || err == nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placeClicks != 2 {
		t.Errorf("clicked %d times, want 2", r.placeClicks)
	}
	if name, _ := w[target]; name != "air" {
		t.Errorf("target holds %q", name)
	}
}

// A stack that only the main inventory holds has to first travel to the
// hotbar. When the server stays silent about that move the skill gives up
// with its own reason, after the wait answerTicks bounds, instead of
// spinning until the whole task times out.
func TestPlaceBlockGivesUpWhenTheMoveIsUnanswered(t *testing.T) {
	w := flatWorld(12)
	r := newRig(t, w, feetAt(1, 1, 2))
	r.give(12, idCobblestone, 8)
	r.dropResponses = true
	target := protocol.BlockPos{7, 1, 7}
	st, err := r.run(NewPlaceBlock(w, r.self, target, "cobblestone"), 600)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "no answer to the move") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placeClicks != 0 {
		t.Errorf("placed %d times with the stack away from the hand", r.placeClicks)
	}
	if name, _ := w[target]; name != "air" {
		t.Errorf("target holds %q", name)
	}
}

func TestPlaceBlockReadyNeedsTheItemOnlyOutsideCreative(t *testing.T) {
	w := flatWorld(12)
	p := NewPlaceBlock(w, nil, protocol.BlockPos{7, 1, 7}, "cobblestone")
	if err := p.Ready(belief.Snapshot{}); err == nil || !strings.Contains(err.Error(), "no cobblestone in inventory") {
		t.Errorf("survival, empty inventory: err = %v", err)
	}
	if err := p.Ready(belief.Snapshot{Creative: true}); err != nil {
		t.Errorf("creative, empty inventory: err = %v", err)
	}
}

// A unit off the middle of the next cell has its side in the target, where the
// server refuses a solid block. It steps clear before it clicks.
func TestPlaceBlockStepsOutOfTheTarget(t *testing.T) {
	w := flatWorld(12)
	target := protocol.BlockPos{8, 1, 6}
	r := newRig(t, w, mgl32.Vec3{8.29, 1, 5.76})
	r.give(3, idCobblestone, 8)
	// The click is written under the actuator's lock, so the pose is noted
	// between ticks.
	feet := r.Pose().Feet
	r.onTick = func() { feet = r.Pose().Feet }
	clicks := 0
	r.onWrite = func(pk packet.Packet) bool {
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return false
		}
		if _, use := tx.TransactionData.(*protocol.UseItemTransactionData); use {
			clicks++
			f := feet
			if f.X()+0.3 > 8 && f.X()-0.3 < 9 && f.Z()+0.3 > 6 && f.Z()-0.3 < 7 {
				t.Errorf("clicked with the body in the target, feet at %v", f)
			}
		}
		return false
	}
	st, err := r.run(NewPlaceBlock(w, r.self, target, "cobblestone"), 400)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if clicks != 1 || w[target] != "cobblestone" {
		t.Errorf("%d clicks, target holds %q", clicks, w[target])
	}
}

func TestOnlySolidItemsAreKeptOutOfTheBody(t *testing.T) {
	w := flatWorld(12)
	target := protocol.BlockPos{8, 1, 6}
	for item, want := range map[string]bool{
		"chest": true, "crafting_table": true, "furnace": true, "cobblestone": true, "oak_log": true,
		"torch": false, "oak_sapling": false, "wheat_seeds": false, "potato": false, "carrot": false,
	} {
		p := NewPlaceBlock(w, nil, target, item).(*Place)
		if got := p.standsInTarget(mgl32.Vec3{8.29, 1, 5.76}); got != want {
			t.Errorf("%s: %v, want %v", item, got, want)
		}
	}
}

// intoTarget puts the unit where its body reaches into the cell {8,1,6}.
func (r *rig) intoTarget() {
	r.Actuator.Apply(&packet.MovePlayer{EntityRuntimeID: 1, Position: mgl32.Vec3{8.5, 1 + eyeHeight, 6.5}, Mode: packet.MoveModeTeleport})
}

func inTargetRig(t *testing.T, w simWorld) (*rig, *Place) {
	r := newRig(t, w, mgl32.Vec3{8.5, 1, 6.5})
	r.give(3, idCobblestone, 8)
	return r, NewPlaceBlock(w, r.self, protocol.BlockPos{8, 1, 6}, "cobblestone").(*Place)
}

// In the middle of the target there is no stepping to the centre of this cell:
// the unit has to walk to another.
func TestPlaceBlockWalksOutOfTheTargetCell(t *testing.T) {
	w := flatWorld(12)
	r, p := inTargetRig(t, w)
	st, err := r.run(p, 400)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if f := r.Pose().Feet; inBody(f[0], f[1], f[2], p.target) || w[p.target] != "cobblestone" {
		t.Errorf("feet at %v, target holds %q", f, w[p.target])
	}
}

func TestPlaceBlockFailsWithNowhereToStepTo(t *testing.T) {
	w := flatWorld(12)
	for x := int32(2); x <= 14; x++ {
		for z := int32(0); z <= 12; z++ {
			for y := int32(1); y <= 8; y++ {
				if x != 8 || z != 6 {
					w[protocol.BlockPos{x, y, z}] = "stone"
				}
			}
		}
	}
	r, p := inTargetRig(t, w)
	st, err := r.run(p, 400)
	if st != Failed || !errors.Is(err, errInBody) || !strings.Contains(err.Error(), "nowhere in reach") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placeClicks != 0 {
		t.Errorf("clicked %d times", r.placeClicks)
	}
}

func TestPlaceBlockStopsSteppingAsideAfterItsTries(t *testing.T) {
	r, p := inTargetRig(t, flatWorld(12))
	p.asides = placeAsides
	st, err := r.run(p, 400)
	if st != Failed || !errors.Is(err, errInBody) || r.placeClicks != 0 {
		t.Fatalf("status %v, err %v, %d clicks", st, err, r.placeClicks)
	}
}

// A unit held on its pillar must not walk off it to make room.
func TestPlaceBlockFromAPillarDoesNotStepAside(t *testing.T) {
	r, p := inTargetRig(t, flatWorld(12))
	p.ap.stay = true
	before := r.Pose().Feet
	st, err := r.run(p, 100)
	if st != Failed || !errors.Is(err, errInBody) {
		t.Fatalf("status %v, err %v", st, err)
	}
	if after := r.Pose().Feet; after != before || r.placeClicks != 0 {
		t.Errorf("moved from %v to %v, clicked %d times", before, after, r.placeClicks)
	}
}

func TestPlaceBlockRetriesFromClearOfTheTarget(t *testing.T) {
	w := flatWorld(12)
	r := newRig(t, w, feetAt(8, 1, 4))
	// The rig's server never confirms a log, so there is a second click.
	r.give(3, idOakLog, 8)
	p := NewPlaceBlock(w, r.self, protocol.BlockPos{8, 1, 6}, "oak_log").(*Place)
	pushed, seen := false, 0
	r.onTick = func() {
		f := r.Pose().Feet
		if r.placeClicks > seen {
			seen = r.placeClicks
			if inBody(f[0], f[1], f[2], p.target) {
				t.Errorf("click %d with the body in the target, feet at %v", seen, f)
			}
		}
		if seen == 1 && !pushed {
			pushed = true
			r.intoTarget()
		}
	}
	if st, _ := r.run(p, 600); st != Failed || r.placeClicks != 2 {
		t.Fatalf("status %v after %d clicks", st, r.placeClicks)
	}
}

// The first click's block can show only once the retry is already walking back
// into place. That is the block asked for, not a cell taken by something else.
func TestPlaceBlockTakesALateBlockForItsOwn(t *testing.T) {
	w := flatWorld(12)
	r := newRig(t, w, feetAt(8, 1, 4))
	// The rig's server never confirms a log; the world is filled in by hand.
	r.give(3, idOakLog, 8)
	p := NewPlaceBlock(w, r.self, protocol.BlockPos{8, 1, 6}, "oak_log").(*Place)
	pushed := false
	r.onTick = func() {
		switch {
		case r.placeClicks != 1:
		case !pushed:
			pushed = true
			r.intoTarget()
		case p.retried:
			w[p.target] = "oak_log"
		}
	}
	st, err := r.run(p, 600)
	if st != Done || err != nil || r.placeClicks != 1 || p.Progress() != 1 {
		t.Fatalf("status %v, err %v, %d clicks", st, err, r.placeClicks)
	}
}

// The only cell to step to is on top of a block beside the target, which takes
// a walk with a jump in it: heading straight for it would not get there.
func TestPlaceBlockWalksRoundToStepOutOfTheTarget(t *testing.T) {
	w := flatWorld(12)
	// Everything around the target is walled but the low block to its east.
	for _, c := range []protocol.BlockPos{{7, 1, 5}, {7, 1, 6}, {7, 1, 7}, {8, 1, 5}, {8, 1, 7}, {9, 1, 5}, {9, 1, 7}} {
		for y := int32(1); y <= 3; y++ {
			w[protocol.BlockPos{c.X(), y, c.Z()}] = "stone"
		}
	}
	w[protocol.BlockPos{9, 1, 6}] = "stone"
	r, p := inTargetRig(t, w)
	st, err := r.run(p, 400)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if f := r.Pose().Feet; f.Y() < 2 || inBody(f[0], f[1], f[2], p.target) || w[p.target] != "cobblestone" {
		t.Errorf("feet at %v, target holds %q", f, w[p.target])
	}
}
