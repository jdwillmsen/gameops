package life

import (
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/memory"
)

func memoryAt(t *testing.T, path string) *memory.Store {
	t.Helper()
	m, err := memory.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m.SetWorld("lab")
	return m
}

// rememberRig is a unit whose record is at path, standing at at.
func rememberRig(t *testing.T, path string, at mgl32.Vec3, edit func(*Config)) *rig {
	t.Helper()
	cfg := defaults
	cfg.Wander, cfg.Memory = false, memoryAt(t, path)
	if edit != nil {
		edit(&cfg)
	}
	r := newRig(t, cfg, at)
	r.tracker.Apply(&packet.MovePlayer{EntityRuntimeID: selfID, Position: at.Add(mgl32.Vec3{0, 1.62, 0})})
	r.tracker.Apply(&packet.InventoryContent{WindowID: 0, Content: make([]protocol.ItemInstance, 36)})
	return r
}

func recovering(c *Config) { c.Recover = true }

func TestARestartedUnitStillWalksBackToItsDrops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	// The first life dies and its process ends before the walk starts.
	first := rememberRig(t, path, start, recovering)
	first.perish()
	first.respawnTo(respawnAt)
	first.l.Engaged(first.a.Pose(), first.tracker.Snapshot())

	second := rememberRig(t, path, respawnAt, recovering)
	second.run(2)
	if second.count("recover_started") != 1 {
		t.Fatalf("log = %+v", second.log.lines)
	}
	if d := second.until(600, func() bool { return dist(second.feet(), start) < 2.5 }); d >= 600 {
		t.Fatalf("never got back; at %v", second.feet())
	}
	if d := second.until(900, func() bool { return second.count("recover_done")+second.count("recover_failed") > 0 }); d >= 900 {
		t.Fatalf("the trip never ended: %+v", second.log.lines)
	}

	third := rememberRig(t, path, respawnAt, recovering)
	third.run(5)
	if third.count("recover_started") != 0 {
		t.Error("made the trip again for a death already tried")
	}
}

func TestARestartMidWalkDoesNotLoseTheTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	first := rememberRig(t, path, start, recovering)
	first.perish()
	first.respawnTo(respawnAt)
	first.run(2)
	if first.count("recover_started") != 1 {
		t.Fatalf("log = %+v", first.log.lines)
	}

	second := rememberRig(t, path, respawnAt, recovering)
	second.run(2)
	if second.count("recover_started") != 1 {
		t.Fatalf("log = %+v", second.log.lines)
	}
}

func TestADeathThatLostNothingIsNotKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	r := rememberRig(t, path, start, recovering)
	r.run(3)
	r.die()
	r.respawnTo(respawnAt)
	r.run(3)
	if _, _, ok := memoryAt(t, path).RecalledDeath(); ok {
		t.Error("kept a death with nothing to walk back for")
	}
}

var (
	bedCell   = protocol.BlockPos{6, 1, 5}
	bedStand  = protocol.BlockPos{5, 1, 5}
	bedMemory = memory.Bed{Stand: [3]int32{5, 1, 5}, Bed: [3]int32{6, 1, 5}}
)

func TestABedItRespawnsAtBecomesHome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	r := rememberRig(t, path, mgl32.Vec3{5.5, 1, 5.5}, nil)
	r.w.over[bedCell] = "bed"
	r.run(2)
	r.tracker.Apply(&packet.SetSpawnPosition{SpawnType: packet.SpawnTypePlayer, Position: bedStand})
	r.run(2)
	if b, ok := memoryAt(t, path).RecalledBed(); !ok || b != bedMemory {
		t.Fatalf("remembered %+v, %v", b, ok)
	}
	if r.count("home_learned") != 1 || r.count("home_started") != 0 {
		t.Fatalf("log = %+v", r.log.lines)
	}

	// A new process, away from the bed, walks back to it.
	away := rememberRig(t, path, start, nil)
	away.w.over[bedCell] = "bed"
	away.run(2)
	if away.count("home_started") != 1 {
		t.Fatalf("log = %+v", away.log.lines)
	}
	if d := away.until(1500, func() bool { return dist(away.feet(), mgl32.Vec3{5.5, 1, 5.5}) < 2.5 }); d >= 1500 {
		t.Fatalf("never got home; at %v", away.feet())
	}
}

func TestABedThatIsGoneIsForgotten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	if err := memoryAt(t, path).RememberBed(bedMemory); err != nil {
		t.Fatal(err)
	}
	r := rememberRig(t, path, start, nil)
	r.run(5)
	if _, ok := memoryAt(t, path).RecalledBed(); ok {
		t.Error("still remembers a bed that is not there")
	}
	if r.count("home_forgotten") != 1 || r.l.Tending(r.tracker.Snapshot(), true) {
		t.Errorf("log = %+v", r.log.lines)
	}
}

func TestAConfiguredHomeOutranksARememberedBed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	if err := memoryAt(t, path).RememberBed(bedMemory); err != nil {
		t.Fatal(err)
	}
	home := protocol.BlockPos{20, 1, 22}
	r := rememberRig(t, path, start, func(c *Config) { c.Home = &home })
	r.run(5)
	if r.count("home_started") != 0 || r.count("home_forgotten") != 0 {
		t.Errorf("log = %+v", r.log.lines)
	}
}
