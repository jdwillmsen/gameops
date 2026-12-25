package skill

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const idCrystal = 426

func init() {
	itemTable = append(itemTable, protocol.ItemEntry{Name: "minecraft:end_crystal", RuntimeID: idCrystal})
}

var rimPos = protocol.BlockPos{7, 1, 7}

// crystalRig is a unit in the End holding four crystals beside one block of
// bedrock, on a server that takes one for each click on top of it.
func crystalRig(t *testing.T, takes bool) (*rig, Skill) {
	t.Helper()
	return crystalRigAt(t, takes, feetAt(1, 1, 2))
}

func crystalRigAt(t *testing.T, takes bool, feet mgl32.Vec3) (*rig, Skill) {
	t.Helper()
	w := flatWorld(12)
	w[rimPos] = "bedrock"
	r := newRig(t, w, feet)
	r.tracker.Spawn(1, feet, 0, 0, packet.DimensionEnd)
	r.give(0, idCrystal, 4)
	// Answered on the tick: the unit still holds its lock while it writes.
	took := -1
	r.onWrite = func(pk packet.Packet) bool {
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return false
		}
		u, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
		if !ok {
			return false
		}
		if takes && u.BlockPosition == rimPos && u.BlockFace == crystalFace {
			took = int(u.HotBarSlot)
		}
		return true
	}
	r.onTick = func() {
		if took >= 0 {
			r.give(took, idCrystal, int(r.inv[took].count)-1)
			took = -1
		}
	}
	return r, NewPlaceCrystal(r.world, r.self, rimPos)
}

func TestPlaceCrystalSetsOneFromBesideTheBlock(t *testing.T) {
	r, sk := crystalRig(t, true)
	st, err := r.run(sk, 400)
	if st != Done || err != nil {
		t.Fatalf("run = %v, %v", st, err)
	}
	d := r.Actuator.Pose().Feet.Sub(centre(rimPos))
	if flat := d.X()*d.X() + d.Z()*d.Z(); flat < 1.5*1.5 {
		t.Errorf("placed from %v blocks squared away; the crystal would overlap the unit", flat)
	}
}

func TestPlaceCrystalStepsBackFromABlockItStartsBeside(t *testing.T) {
	r, sk := crystalRigAt(t, true, feetAt(6, 1, 7))
	if st, err := r.run(sk, 400); st != Done || err != nil {
		t.Fatalf("run = %v, %v", st, err)
	}
	d := r.Actuator.Pose().Feet.Sub(centre(rimPos))
	if flat := d.X()*d.X() + d.Z()*d.Z(); flat < 1.5*1.5 {
		t.Errorf("placed from %v blocks squared away; the crystal would overlap the unit", flat)
	}
}

func TestPlaceCrystalFailsWhenTheServerTakesNothing(t *testing.T) {
	r, sk := crystalRig(t, false)
	if st, err := r.run(sk, 400); st != Failed || !errors.Is(err, errNoCrystalPlaced) {
		t.Fatalf("run = %v, %v", st, err)
	}
}

func TestPlaceCrystalRefusesABlockWithFireOnIt(t *testing.T) {
	r, sk := crystalRig(t, true)
	r.world[protocol.BlockPos{7, 2, 7}] = "fire"
	if st, err := r.run(sk, 400); st != Failed || !errors.Is(err, errCrystalBlocked) {
		t.Fatalf("run = %v, %v", st, err)
	}
}

func TestPlaceCrystalNeedsTheEndAndACrystal(t *testing.T) {
	r, sk := crystalRig(t, true)
	s := r.self()
	if err := sk.Ready(s); err != nil {
		t.Errorf("Ready in the End with crystals: %v", err)
	}
	s.Dimension = packet.DimensionOverworld
	if sk.Ready(s) == nil {
		t.Error("Ready in the Overworld")
	}
	s = r.self()
	s.Inventory = nil
	if sk.Ready(s) == nil {
		t.Error("Ready with no crystal")
	}
}
