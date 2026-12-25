package skill

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// A unit that has just stepped out of a cell is still moving, and the server
// may not yet have it clear: a click sent then is turned down.
func TestBuildWaitsToStandStillBeforeFillingTheCellItLeft(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	r := newRig(t, w, feetAt(5, 1, 5))
	r.creative, r.lags, r.avoid = true, true, at
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	if st, err := r.run(b, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.refused != 0 || w[at] != "cobblestone" {
		t.Errorf("%d clicks refused, cell %q", r.refused, w[at])
	}
}

// A unit judged clear while it still carries speed glides back into the cell.
func TestBuildJudgesTheCellOnlyOnceTheUnitStops(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	r := newRig(t, w, feetAt(5, 1, 5))
	r.creative = true
	var b *Build
	pushed := false
	r.onTick = func() {
		f := r.Pose().Feet
		if !pushed && !bodyIn(f, at) && b.stage == bsStepOff {
			pushed = true
			v := mgl32.Vec2{5.5 - f.X(), 5.5 - f.Z()}.Normalize().Mul(0.5)
			r.send(&packet.SetActorMotion{EntityRuntimeID: 1, Velocity: mgl32.Vec3{v.X(), 0, v.Y()}})
		}
	}
	clicks := 0
	r.onPlaced = func(*protocol.UseItemTransactionData, protocol.BlockPos, float32) {
		clicks++
		if p := r.Pose(); p.Carry.Len() > settledSpeed || bodyIn(p.Feet, at) {
			t.Errorf("clicked at %v carrying %v", p.Feet, p.Carry)
		}
	}
	b = NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	if st, err := r.run(b, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if !pushed || clicks != 1 {
		t.Errorf("pushed %v, %d clicks", pushed, clicks)
	}
}

func TestBuildFinishesAJumpOffTheCellBeforeStopping(t *testing.T) {
	w := flatWorld(14)
	at := protocol.BlockPos{5, 1, 5}
	// The unit stands in a one-block hole, so the only way off is a jump.
	for x := int32(1); x <= 9; x++ {
		for z := int32(1); z <= 9; z++ {
			if x != at.X() || z != at.Z() {
				w[protocol.BlockPos{x, 1, z}] = "stone"
			}
		}
	}
	r := newRig(t, w, feetAt(5, 1, 5))
	r.creative = true
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "cobblestone"}}})
	walked, jumped, dropped := false, false, false
	r.onTick = func() {
		p := r.Pose()
		walked = walked || b.nav != nil
		if walked && !p.OnGround && !bodyIn(p.Feet, at) {
			jumped = true
			dropped = dropped || b.nav == nil
		}
	}
	if st, err := r.run(b, 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if !jumped || dropped {
		t.Errorf("clear of the cell in the air %v, walk dropped there %v", jumped, dropped)
	}
}
