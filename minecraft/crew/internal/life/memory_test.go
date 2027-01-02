package life

import (
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/memory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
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

// hub is where a rejoining unit first stands, far from the yard it died in.
var hub = start.Add(mgl32.Vec3{360, 0, 0})

func diedAndKept(t *testing.T, path string) {
	t.Helper()
	first := rememberRig(t, path, start, recovering)
	first.perish()
	first.respawnTo(respawnAt)
	first.run(2)
	if first.count("recover_started") != 1 {
		t.Fatalf("log = %+v", first.log.lines)
	}
}

func TestARestartedUnitFarFromItsDeathWaitsToBeMovedNear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	second := rememberRig(t, path, hub, recovering)
	second.run(28) // 1.4 s, when the live skip fired
	if second.count("recover_skipped") != 0 || second.count("recover_started") != 0 {
		t.Fatalf("judged too far on the first look: %+v", second.log.lines)
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); !ok {
		t.Fatal("forgot a death the drops can still be at")
	}

	second.respawnTo(respawnAt)
	second.run(5)
	if second.count("recover_started") != 1 {
		t.Fatalf("never set out once moved near: %+v", second.log.lines)
	}
}

func TestARestartedUnitThatStaysFarDropsTheDeathWhenTheDropsAreGone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	second := rememberRig(t, path, hub, recovering)
	second.run(5)
	if second.count("recover_skipped") != 0 {
		t.Fatalf("judged too far on the first look: %+v", second.log.lines)
	}
	second.l.tick += recoverWindow + 1
	second.run(3)
	if got := reasons(second); len(got) != 1 || got[0] != "too_late" {
		t.Errorf("skips = %v, log = %+v", got, second.log.lines)
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); ok {
		t.Error("kept a death whose drops are gone")
	}
}

func TestATeleportWhileWaitingDoesNotStartAWalkPastTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	second := rememberRig(t, path, hub, recovering)
	second.run(5)
	second.respawnTo(start.Add(mgl32.Vec3{150, 0, 0}))
	second.run(5)
	if second.count("recover_started") != 0 || second.count("recover_skipped") != 0 {
		t.Fatalf("started or dropped a walk still past the limit: %+v", second.log.lines)
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); !ok {
		t.Fatal("forgot a death the drops can still be at")
	}
}

func TestADeathWhileTheProcessRunsIsStillTooFarAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	r := rememberRig(t, path, start, recovering)
	r.perish()
	r.respawnTo(hub)
	r.run(5)
	if got := reasons(r); len(got) != 1 || got[0] != "too_far" || r.count("recover_started") != 0 {
		t.Errorf("skips = %v, log = %+v", got, r.log.lines)
	}
}

func TestAWaitingRememberedDeathDoesNotSendTheUnitHomeOrToTheKit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	home := protocol.BlockPos{35, 1, 35}
	second := rememberRig(t, path, hub, func(c *Config) {
		c.Recover = true
		c.Home = &home
		c.Kit = &Kit{Chest: protocol.BlockPos{30, 0, 30}, Food: 6}
	})
	visits := 0
	second.l.makeKit = func(bool, int) skill.Skill {
		visits++
		return &visit{r: second, ticks: 5}
	}
	second.run(kitSettleTicks + 20)
	if second.count("home_started") != 0 || visits != 0 || second.count("recover_started") != 0 {
		t.Fatalf("left the wait: home %d kit %d recover %d; log = %+v",
			second.count("home_started"), visits, second.count("recover_started"), second.log.lines)
	}

	second.respawnTo(respawnAt)
	second.run(5)
	if second.count("recover_started") != 1 {
		t.Fatalf("never set out once moved near: %+v", second.log.lines)
	}
	if d := second.until(900, func() bool { return second.count("recover_done")+second.count("recover_failed") > 0 }); d >= 900 {
		t.Fatalf("the trip never ended: %+v", second.log.lines)
	}
	at := second.feet()
	second.tracker.Apply(&packet.MovePlayer{EntityRuntimeID: selfID, Position: at.Add(mgl32.Vec3{0, 1.62, 0})})
	if d := second.until(1500, func() bool { return second.count("home_done") == 1 }); d >= 1500 {
		t.Fatalf("home stayed blocked after the wait: %+v", second.log.lines)
	}
	second.run(kitSettleTicks + 20)
	if visits != 1 {
		t.Errorf("kit visits = %d after the wait, want 1; log = %+v", visits, second.log.lines)
	}
}

func TestARememberedBedIsStillHomeAfterAWaitingDeath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)
	if err := memoryAt(t, path).RememberBed(bedMemory); err != nil {
		t.Fatal(err)
	}

	second := rememberRig(t, path, hub, recovering)
	second.w.over[bedCell] = "bed"
	second.run(10)
	if second.count("home_started") != 0 || second.count("home_forgotten") != 0 {
		t.Fatalf("acted on the bed during the wait: %+v", second.log.lines)
	}
	if _, ok := memoryAt(t, path).RecalledBed(); !ok {
		t.Fatal("forgot the bed while waiting on the death")
	}

	second.respawnTo(respawnAt)
	second.run(5)
	if d := second.until(900, func() bool { return second.count("recover_done")+second.count("recover_failed") > 0 }); d >= 900 {
		t.Fatalf("the trip never ended: %+v", second.log.lines)
	}
	at := second.feet()
	second.tracker.Apply(&packet.MovePlayer{EntityRuntimeID: selfID, Position: at.Add(mgl32.Vec3{0, 1.62, 0})})
	second.run(5)
	if second.count("home_started") != 1 {
		t.Errorf("did not walk to the remembered bed after the wait: %+v", second.log.lines)
	}
}

func TestAfterTheSettleAFarUnitWorksWhileTheDeathIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	home := protocol.BlockPos{35, 1, 35}
	second := rememberRig(t, path, hub, func(c *Config) {
		c.Recover = true
		c.Home = &home
	})
	second.run(recoverSettleTicks + 5)
	if second.count("recover_skipped") != 0 || second.count("recover_started") != 0 {
		t.Fatalf("judged the far death during or after the settle: %+v", second.log.lines)
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); !ok {
		t.Fatal("forgot a death the drops can still be at")
	}
	if second.count("home_started") != 1 {
		t.Fatalf("home stayed blocked after the settle: %+v", second.log.lines)
	}
	if second.l.Tending(second.tracker.Snapshot(), true) && second.l.home.visit == nil {
		t.Fatal("a queued task would still be held after the settle")
	}

	second.respawnTo(respawnAt)
	second.run(5)
	if second.count("recover_started") != 1 {
		t.Fatalf("never set out once moved near after the settle: %+v", second.log.lines)
	}
}

func TestAFarUnitTakesAQueuedTaskAfterTheSettle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	second := rememberRig(t, path, hub, recovering)
	second.run(recoverSettleTicks + 2)
	if second.l.Tending(second.tracker.Snapshot(), true) {
		t.Fatal("a queued task was still held after the settle")
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); !ok {
		t.Fatal("forgot a death the drops can still be at")
	}
	if second.count("recover_skipped") != 0 {
		t.Errorf("logged a skip during the wait: %+v", second.log.lines)
	}
}

func TestTheUnitEatsAndFightsDuringTheRecoverHold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	hungry := rememberRig(t, path, hub, recovering)
	hungry.give(1, idBread, 3)
	hungry.setHunger(12)
	hungry.setHealth(20)
	hungry.run(3)
	if hungry.uses() == 0 && !hungry.l.eat.active {
		t.Fatalf("did not eat during the hold: %+v", hungry.log.lines)
	}

	path2 := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path2)
	fighter := rememberRig(t, path2, hub, recovering)
	fighter.run(2)
	fighter.spawn(80, "minecraft:zombie", hub.Add(mgl32.Vec3{2.5, 0, 0}))
	if !fighter.step() {
		t.Fatal("did not fight during the hold")
	}
}

func TestASecondSpawnDoesNotHoldTheSameDeathAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	diedAndKept(t, path)

	second := rememberRig(t, path, hub, recovering)
	second.run(recoverSettleTicks + 2)
	if second.l.Tending(second.tracker.Snapshot(), true) {
		t.Fatal("still holding after the settle")
	}
	second.l.Spawn(selfID)
	second.tracker.Apply(&packet.MovePlayer{EntityRuntimeID: selfID, Position: hub.Add(mgl32.Vec3{0, 1.62, 0})})
	second.run(5)
	if second.l.Tending(second.tracker.Snapshot(), true) {
		t.Fatal("a second spawn held the same death still again")
	}
	if _, _, ok := memoryAt(t, path).RecalledDeath(); !ok {
		t.Fatal("forgot a death the drops can still be at")
	}
	if second.count("recover_skipped") != 0 {
		t.Errorf("logged a skip after the second spawn: %+v", second.log.lines)
	}
}
