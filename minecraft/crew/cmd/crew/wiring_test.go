package main

import (
	"context"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/squadmsg"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/statusapi"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
)

type recordingConn struct {
	mu  sync.Mutex
	out []packet.Packet
}

func (c *recordingConn) WritePacket(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, pk)
	return nil
}

func (c *recordingConn) loadingScreenEnds() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, pk := range c.out {
		if l, ok := pk.(*packet.ServerBoundLoadingScreen); ok && l.Type == packet.LoadingScreenTypeEnd {
			n++
		}
	}
	return n
}

type noNames struct{}

func (noNames) BlockName(uint32) (string, bool) { return "", false }

type forever struct{}

func (forever) Name() string                { return "forever" }
func (forever) Ready(belief.Snapshot) error { return nil }
func (forever) Step(context.Context, skill.Actuator) (skill.Status, error) {
	return skill.Running, nil
}

func TestSessionWiresTasksToTheReadLoop(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	conn := &recordingConn{}
	runner := task.NewRunner(func(task.Template) ([]skill.Skill, error) {
		return []skill.Skill{forever{}}, nil
	}, nil, tracker.Snapshot, time.Minute, nopLog{})
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, conn)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runner.Run(ctx)

	u.apply(&packet.ContainerOpen{WindowID: 3, ContainerPosition: protocol.BlockPos{1, 2, 3}})
	if u.actuator() != nil {
		t.Fatal("actuator built before the real position was known")
	}

	u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})
	if u.actuator() == nil {
		t.Fatal("no actuator after the spawn position arrived")
	}
	if got := conn.loadingScreenEnds(); got != 1 {
		t.Fatalf("loading screen ended %d times, want once", got)
	}
	if got := u.actuator().Pose().Feet; got.Sub(mgl32.Vec3{4, 100, 5}).Len() > 0.001 {
		t.Fatalf("start pose = %v, want the feet under the believed position", got)
	}
	if held := tracker.GridHeld(); held == nil || *held {
		t.Fatalf("grid held = %v for a unit that has crafted nothing, want false", held)
	}
	// Either grid counts.
	for _, cell := range []uint32{28, 32} {
		// Filled first, then emptied, so no cell is left holding for the next one.
		for _, count := range []uint16{1, 0} {
			want := count > 0
			u.apply(&packet.InventorySlot{WindowID: protocol.WindowIDUI, Slot: cell, NewItem: protocol.ItemInstance{Stack: protocol.ItemStack{Count: count}}})
			if held := tracker.GridHeld(); held == nil || *held != want {
				t.Fatalf("cell %d holding %d: grid held = %v, want %v", cell, count, held, want)
			}
		}
	}

	u.apply(&packet.ContainerOpen{WindowID: 3, ContainerPosition: protocol.BlockPos{1, 2, 3}})
	if open, id, _ := u.actuator().Container(); !open || id != 3 {
		t.Fatalf("container = %v, %d; the read loop's ContainerOpen never reached the actuator", open, id)
	}

	if _, err := runner.Submit(task.Template{Template: "gather_and_deposit"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return runner.List()[0].State == task.Running })
	u.end()
	if held := tracker.GridHeld(); held != nil {
		t.Errorf("grid held = %v once the session ended, want unknown", *held)
	}
	if got := runner.List()[0]; got.State != task.Failed || got.Reason != "session ended" {
		t.Fatalf("task = %s %q, want failed: session ended", got.State, got.Reason)
	}
}

// waitFor only bounds a hang. Callers wait for up to 40 of the runner's 50ms
// ticks, which takes two seconds at the very least, so the bound must sit far
// above that.
func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type nopLog struct{}

func (nopLog) Info(string, map[string]any)  {}
func (nopLog) Error(string, map[string]any) {}

func TestTaskRoutesExistOnlyWithAToken(t *testing.T) {
	tracker := belief.New(time.Now)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	for token, want := range map[string]int{"": http.StatusNotFound, "tok": http.StatusUnauthorized} {
		rec := httptest.NewRecorder()
		statusHandler(tracker, "dev", statusapi.Unit{}, nil, runner, token).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/tasks", nil))
		if rec.Code != want {
			t.Errorf("token %q: GET /v1/tasks = %d, want %d", token, rec.Code, want)
		}
	}
}

// The state route is open to anyone the gateway lets through, so it must show
// what the unit is doing without ever carrying or enabling control.
func TestStateShowsTasksButNeverTheTokenOrControl(t *testing.T) {
	const token = "s3cret-token"
	tracker := belief.New(time.Now)
	runner := task.NewRunner(func(task.Template) ([]skill.Skill, error) {
		return []skill.Skill{forever{}}, nil
	}, nil, tracker.Snapshot, time.Minute, nopLog{})
	submitted, err := runner.Submit(task.Template{Template: "gather_and_deposit", Item: "minecraft:log", Qty: 4})
	if err != nil {
		t.Fatal(err)
	}

	for _, tok := range []string{"", token} {
		h := statusHandler(tracker, "dev", statusapi.Unit{}, nil, runner, tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/state", nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, submitted.ID) {
			t.Errorf("token %q: state = %d %s", tok, rec.Code, body)
		}
		if tok != "" && strings.Contains(body, tok) {
			t.Errorf("state leaks the task token: %s", body)
		}
		if strings.Contains(strings.ToLower(body), "chest") {
			t.Errorf("state leaks the task request: %s", body)
		}
	}

	h := statusHandler(tracker, "dev", statusapi.Unit{}, nil, runner, "")
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/v1/tasks"},
		{http.MethodPost, "/v1/tasks/" + submitted.ID + "/cancel"},
		{http.MethodPost, "/v1/state"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(`{"template":"gather_and_deposit"}`)))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s with no token = %d, want 404 or 405", c.method, c.path, rec.Code)
		}
	}
	if got := runner.List()[0].State; got != task.Queued {
		t.Errorf("task state = %s; the status routes changed it", got)
	}
}

func TestUnitsOwnHotbarSelectionReachesTheTracker(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{}, 0, 0, 0)
	conn := &recordingConn{}
	w := heldRecorder{packetWriter: conn, runtimeID: 7, tracker: tracker}

	_ = w.WritePacket(&packet.MobEquipment{EntityRuntimeID: 9, HotBarSlot: 2})
	if tracker.Snapshot().HeldKnown {
		t.Fatal("another entity's equipment moved the unit's selection")
	}
	_ = w.WritePacket(&packet.MobEquipment{EntityRuntimeID: 7, HotBarSlot: 5})
	if s := tracker.Snapshot(); !s.HeldKnown || s.HeldSlot != 5 {
		t.Errorf("held = %d known %v, want 5", s.HeldSlot, s.HeldKnown)
	}
	if len(conn.out) != 2 {
		t.Errorf("forwarded %d packets, want 2", len(conn.out))
	}
}

func TestDeathClearsTheOpenContainer(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{}, 0, 0, 0)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, &recordingConn{})
	_ = u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{0, 101.62, 0}})
	_ = u.apply(&packet.ContainerOpen{WindowID: 3})
	u.died()
	if open, _, _ := u.actuator().Container(); open {
		t.Fatal("the container survived the unit's death")
	}
}

func (c *recordingConn) countInputs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, pk := range c.out {
		if _, ok := pk.(*packet.PlayerAuthInput); ok {
			n++
		}
	}
	return n
}

func TestAnIdleUnitKeepsTicking(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	conn := &recordingConn{}
	world := blocks.New(noNames{}, 4)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	lf := life.New(life.Config{Wander: true, Radius: 8, Defend: true}, world, tracker.Snapshot, nopLog{}, rand.New(rand.NewSource(1)))
	runner.SetReflex(lf)
	u := newUnit(7, tracker, world, nil, runner, lf, conn)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runner.Run(ctx)

	u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})
	waitFor(t, func() bool { return conn.countInputs() >= 5 })

}

func TestUnitsOwnWalkingReachesTheTracker(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{}, 0, 0, 0)
	conn := &recordingConn{}
	w := heldRecorder{packetWriter: conn, runtimeID: 7, tracker: tracker}

	_ = w.WritePacket(&packet.PlayerAuthInput{Position: mgl32.Vec3{3.5, 65.62, -392.5}, Yaw: 90, Pitch: 10})
	s := tracker.Snapshot()
	if !s.PositionKnown || s.Position != [3]float32{3.5, 65.62, -392.5} || s.Yaw != 90 || s.Pitch != 10 {
		t.Errorf("snapshot = %+v, want the position the unit just sent", s)
	}
	if len(conn.out) != 1 {
		t.Errorf("forwarded %d packets, want 1", len(conn.out))
	}
}

func TestLifeConfigTurnsTheKitOnOnlyWithAChest(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	lc := lifeConfig(config.Config{IdleWander: true, IdleRadius: 5, Defend: true, Eat: true, KitFood: 8}, world)
	if lc.Kit != nil || !lc.Eat || !lc.Wander || lc.Radius != 5 || !lc.Defend {
		t.Errorf("no chest: %+v", lc)
	}
	lc = lifeConfig(config.Config{KitChest: &[3]int32{1, 2, 3}, KitFood: 12}, world)
	if lc.Kit == nil || lc.Kit.Chest != (protocol.BlockPos{1, 2, 3}) || lc.Kit.Food != 12 || lc.Kit.World == nil {
		t.Errorf("with a chest: %+v", lc.Kit)
	}
}

func TestLifeConfigCarriesTheFoodChest(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	lc := lifeConfig(config.Config{FoodChest: &[3]int32{1, 2, 3}}, world)
	if lc.FoodChest == nil || *lc.FoodChest != (protocol.BlockPos{1, 2, 3}) || lc.World == nil {
		t.Errorf("config = %+v", lc)
	}
	if lc := lifeConfig(config.Config{}, world); lc.FoodChest != nil {
		t.Errorf("a food chest by default: %v", lc.FoodChest)
	}
}

func TestLifeConfigCarriesTheVitalsThresholds(t *testing.T) {
	lc := lifeConfig(config.Config{RetreatHealth: 7, EmergencyHealth: 3, RestBelow: 9, TaskMinHealth: 13, TaskMinFood: 15}, blocks.New(noNames{}, 1))
	if want := (life.Vitals{RetreatHealth: 7, EmergencyHealth: 3, RestBelow: 9, TaskMinHealth: 13, TaskMinFood: 15}); lc.Vitals != want {
		t.Errorf("vitals = %+v, want %+v", lc.Vitals, want)
	}
}

func TestLifeConfigCarriesTheKitReachGearAndRecovery(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	lc := lifeConfig(config.Config{KitChest: &[3]int32{1, 2, 3}, KitFood: 8, KitReach: 150, KitGear: true, RecoverDrops: true}, world)
	if lc.Kit == nil || lc.Kit.Reach != 150 || !lc.Kit.Gear || !lc.Recover {
		t.Errorf("config = %+v, kit %+v", lc, lc.Kit)
	}
	if lc := lifeConfig(config.Config{}, world); lc.Recover {
		t.Error("recovery is on by default")
	}
}

func TestLifeConfigTurnsTheInventoryManagerOnOnlyWhenAsked(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	if lc := lifeConfig(config.Config{InvChest: &[3]int32{1, 2, 3}}, world); lc.Inventory != nil {
		t.Error("inventory manager is on by default")
	}
	lc := lifeConfig(config.Config{InvManage: true, InvChest: &[3]int32{1, 2, 3}, InvReach: 120, InvFullSlots: 6, InvKeepFood: 10, InvKeepBlocks: 20, InvKeepFiller: 30, InvSpareTools: 2}, world)
	i := lc.Inventory
	if i == nil || i.Chest == nil || *i.Chest != (protocol.BlockPos{1, 2, 3}) || i.Reach != 120 {
		t.Fatalf("inventory = %+v", i)
	}
	if p := i.Policy; p.FullSlots != 6 || p.KeepFood != 10 || p.KeepBlocks != 20 || p.KeepFiller != 30 || p.SpareTools != 2 {
		t.Errorf("policy = %+v", p)
	}
	if lc := lifeConfig(config.Config{InvManage: true}, world); lc.Inventory == nil || lc.Inventory.Chest != nil {
		t.Errorf("with no chest, inventory = %+v; want drops only", lc.Inventory)
	}
}

func TestLifeConfigCarriesTheNightShelterAndHome(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	lc := lifeConfig(config.Config{NightShelter: true, Home: &[3]int32{4, 70, -9}}, world)
	if !lc.NightShelter || lc.World == nil || lc.Home == nil || *lc.Home != (protocol.BlockPos{4, 70, -9}) {
		t.Errorf("config = %+v", lc)
	}
	if lc := lifeConfig(config.Config{}, world); lc.NightShelter || lc.Home != nil {
		t.Errorf("night shelter or home on by default: %+v", lc)
	}
}

// Only a warrior with crew-control to reach joins a squad; anything else
// keeps the reactive defence and no client.
func TestSquadClientWiresOnlyForAWarriorWithCrewControl(t *testing.T) {
	tracker := belief.New(time.Now)
	base, err := url.Parse("http://crew-control:8080/")
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]config.Config{
		"neither role nor control": {},
		"no role":                  {ControlURL: base},
		"no crew-control":          {Role: "vanguard", Squad: "alpha"},
	} {
		if c := newSquadClient(cfg, tracker.Snapshot, nopLog{}); c != nil {
			t.Errorf("%s: built a squad client", name)
		}
	}
	c := newSquadClient(config.Config{Role: "striker", Squad: "bravo", ControlURL: base, ControlToken: "wt", UnitID: "crew-19"}, tracker.Snapshot, nopLog{})
	if c == nil {
		t.Fatal("a warrior with crew-control got no squad client")
	}
	// The client is the engine's chain of command, and a fresh one has
	// nothing to report from it.
	var chain life.Squad = c
	if _, _, ok := chain.Leader(); ok {
		t.Error("a fresh client already names a leader")
	}
	// The engine looks for the roster on the Squad itself.
	roster, ok := chain.(life.Roster)
	if !ok {
		t.Fatal("the squad the engine is handed is not a roster")
	}
	if n := roster.Down(); n != 0 {
		t.Errorf("a fresh client has %d squadmates down", n)
	}
	if _, ok := roster.Start(); ok {
		t.Error("a fresh client already knows a start")
	}
}

// Health unknown is not a dead heart: a straight copy of belief's zero
// health would read as a reported-death on the squad for a unit the
// server has not said anything about yet.
func TestSquadStatusDoesNotWireADeadHeartBeforeHealthIsKnown(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{1, 65.62, 2}, 0, 0, 0)
	if s := tracker.Snapshot(); s.HealthKnown {
		t.Fatal("a spawned unit knows its health before any report")
	}
	got := squadStatus(tracker.Snapshot())
	if got.HP <= 0 {
		t.Fatalf("unknown health wired hp %g, want a value the store reads as alive", got.HP)
	}
	tracker.Apply(&packet.UpdateAttributes{EntityRuntimeID: 7, Attributes: []protocol.Attribute{
		{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 9}},
	}})
	if got := squadStatus(tracker.Snapshot()); got.HP != 9 {
		t.Fatalf("reported health wired hp %g, want 9", got.HP)
	}
}

// The wire carries what belief holds: hp, food, the held item and where the
// unit stands — feet, under the eye position the server reports.
func TestSquadStatusCarriesBeliefOntoTheWire(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{10, 65.62, -20}, 0, 0, 0)
	tracker.ItemNames([]protocol.ItemEntry{{Name: "minecraft:diamond_sword", RuntimeID: 303}})
	tracker.Apply(&packet.InventorySlot{WindowID: 0, Slot: 4, NewItem: protocol.ItemInstance{
		StackNetworkID: 9, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 303}, Count: 1},
	}})
	tracker.SetHeld(4)
	tracker.Apply(&packet.UpdateAttributes{EntityRuntimeID: 7, Attributes: []protocol.Attribute{
		{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 17}},
		{AttributeValue: protocol.AttributeValue{Name: "minecraft:player.hunger", Value: 12.7}},
	}})
	got := squadStatus(tracker.Snapshot())
	want := squadmsg.Status{HP: 17, Food: 12, Weapon: "diamond_sword", Pos: squadmsg.Pos{X: 10, Y: 64, Z: -20}}
	if got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
}

// A builder role must not reach the warrior path: no life role, no squad seat.
func TestBuilderRolesStayOffTheWarriorPath(t *testing.T) {
	base, _ := url.Parse("http://crew-control.invalid")
	for _, role := range []config.Role{"mender", "builder"} {
		if got := warriorRole(role); got != "" {
			t.Errorf("warriorRole(%q) = %q, want none", role, got)
		}
		cfg := config.Config{Role: role, Lab: true, ControlURL: base, UnitID: "crew-20"}
		if c := newSquadClient(cfg, func() belief.Snapshot { return belief.Snapshot{} }, nopLog{}); c != nil {
			t.Errorf("%s got a squad client", role)
		}
	}
	if got := warriorRole("ranger"); got != "ranger" {
		t.Errorf("warriorRole(ranger) = %q", got)
	}
}

func TestStatusReportsEveryRole(t *testing.T) {
	for _, role := range []config.Role{"", "ranger", "mender", "builder"} {
		got := unitInfo(config.Config{UnitID: "crew-20", Username: "Tinder", Role: role})
		if got.ID != "crew-20" || got.Name != "Tinder" || got.Role != string(role) {
			t.Errorf("role %q: unit = %+v", role, got)
		}
	}
}

func TestCreativeInventorySentBeforeTheActuatorReachesIt(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{}, 0, 0, 0)
	tracker.SetUniqueID(5)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, &recordingConn{})
	u.items = []protocol.ItemEntry{{Name: "minecraft:stone", RuntimeID: 1}, {Name: "minecraft:dirt", RuntimeID: 3}}
	_ = u.apply(&packet.CreativeContent{Items: []protocol.CreativeItem{
		{CreativeItemNetworkID: 604, Item: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 1}, Count: 1}},
	}})
	_ = u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{0, 101.62, 0}})
	_ = u.apply(&packet.UpdatePlayerGameType{GameType: 1, PlayerUniqueID: 5})
	if u.actuator() == nil {
		t.Fatal("the actuator never started")
	}
	// A full hotbar ends a take after it found the item, so the error tells
	// the table was read without the take waiting on a server.
	var slots []protocol.ItemInstance
	for i := 0; i < 9; i++ {
		slots = append(slots, protocol.ItemInstance{StackNetworkID: int32(i + 1), Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 3}, Count: 1}})
	}
	_ = u.apply(&packet.InventoryContent{WindowID: 0, Content: slots})
	if err := u.actuator().TakeCreative("dirt"); !errors.Is(err, act.ErrNoCreativeItem) {
		t.Errorf("dirt: err = %v, want ErrNoCreativeItem", err)
	}
	if err := u.actuator().TakeCreative("stone"); !errors.Is(err, act.ErrHotbarFull) {
		t.Errorf("stone: err = %v, want ErrHotbarFull: the table or the mode never reached the actuator", err)
	}
}

func TestLifeConfigCarriesTheCombatBaselineAndItsDefaultsMatchLife(t *testing.T) {
	world := blocks.New(noNames{}, 1)
	if lc := lifeConfig(config.Config{}, world); lc.Combat != nil {
		t.Errorf("baseline on with it switched off: %+v", lc.Combat)
	}
	t.Setenv("MC_HOST", "h")
	t.Setenv("MC_USERNAME", "u")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	lc := lifeConfig(cfg, world)
	if lc.Combat == nil {
		t.Fatal("baseline off by default")
	}
	if want := life.DefaultCombatBaseline(); *lc.Combat != want {
		t.Errorf("config defaults %+v differ from life's %+v", *lc.Combat, want)
	}
	if err := lc.Combat.Validate(); err != nil {
		t.Error(err)
	}
}

func TestRespawnMoveIsNotAcknowledgedAsATeleport(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	conn := &recordingConn{}
	runner := task.NewRunner(func(task.Template) ([]skill.Skill, error) { return nil, nil }, nil, tracker.Snapshot, time.Minute, nopLog{})
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, conn)
	if err := u.apply(&packet.MovePlayer{EntityRuntimeID: 7, Position: mgl32.Vec3{1, 65.62, 2}, OnGround: true}); err != nil || u.actuator() == nil {
		t.Fatalf("actuator not started: %v", err)
	}
	_ = u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, EntityRuntimeID: 7, Position: mgl32.Vec3{4, 101.62, 5}})
	u.respawned()
	if err := u.actuator().Tick(act.Input{}); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	in, ok := conn.out[len(conn.out)-1].(*packet.PlayerAuthInput)
	if !ok {
		t.Fatalf("last packet = %T", conn.out[len(conn.out)-1])
	}
	if in.InputData.Load(packet.InputFlagHandledTeleport) {
		t.Error("the respawn's own move was acknowledged as a teleport")
	}
	if in.Position != (mgl32.Vec3{4, 101.62, 5}) {
		t.Errorf("position = %v, want the respawn point", in.Position)
	}
}

func TestUnitsRideReachesTheActuator(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	tracker.SetUniqueID(-7)
	conn := &recordingConn{}
	runner := task.NewRunner(func(task.Template) ([]skill.Skill, error) { return nil, nil }, nil, tracker.Snapshot, time.Minute, nopLog{})
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, conn)
	// The link before the position: the actuator does not exist yet.
	_ = u.apply(&packet.SetActorLink{EntityLink: protocol.EntityLink{RiddenEntityUniqueID: 42, RiderEntityUniqueID: -7, Type: protocol.EntityLinkRider}})
	_ = u.apply(&packet.MovePlayer{EntityRuntimeID: 7, Position: mgl32.Vec3{1, 65.62, 2}, OnGround: true})
	if u.actuator() == nil {
		t.Fatal("actuator not started")
	}
	if err := u.actuator().Tick(act.Input{}); err != nil {
		t.Fatal(err)
	}
	if v := u.actuator().Riding(); v != 42 {
		t.Errorf("riding = %d, want 42", v)
	}
}

func TestArriveAcknowledgesADimensionChange(t *testing.T) {
	w := &recordingWriter{}
	if err := arrive(w, 7, &packet.ChangeDimension{Dimension: packet.DimensionEnd, LoadingScreenID: protocol.Option(uint32(3))}); err != nil {
		t.Fatal(err)
	}
	if len(w.sent) != 3 {
		t.Fatalf("sent %d packets, want 3", len(w.sent))
	}
	done, ok := w.sent[1].(*packet.PlayerAction)
	if !ok || done.ActionType != protocol.PlayerActionDimensionChangeDone || done.EntityRuntimeID != 7 {
		t.Errorf("second packet = %+v", w.sent[1])
	}
	end, ok := w.sent[2].(*packet.ServerBoundLoadingScreen)
	if id, has := end.LoadingScreenID.Value(); !ok || end.Type != packet.LoadingScreenTypeEnd || !has || id != 3 {
		t.Errorf("third packet = %+v", w.sent[2])
	}
}

// A unit that dies in the End or the Nether is brought back by a dimension
// change that opens no loading screen.
func TestArriveOpensNoLoadingScreenTheServerDidNot(t *testing.T) {
	w := &recordingWriter{}
	if err := arrive(w, 7, &packet.ChangeDimension{Dimension: packet.DimensionOverworld}); err != nil {
		t.Fatal(err)
	}
	if len(w.sent) != 1 {
		t.Fatalf("sent %d packets, want only the acknowledgement", len(w.sent))
	}
	done, ok := w.sent[0].(*packet.PlayerAction)
	if !ok || done.ActionType != protocol.PlayerActionDimensionChangeDone || done.EntityRuntimeID != 7 {
		t.Errorf("sent %+v", w.sent[0])
	}
}

func TestCloseCreditsAnswersOnlyTheUnitsOwnScreen(t *testing.T) {
	w := &recordingWriter{}
	for _, sc := range []*packet.ShowCredits{
		{PlayerRuntimeID: 8, StatusType: packet.ShowCreditsStatusStart},
		{PlayerRuntimeID: 7, StatusType: packet.ShowCreditsStatusEnd},
	} {
		if err := closeCredits(w, 7, sc); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.sent) != 0 {
		t.Fatalf("answered a screen that was not this unit's: %+v", w.sent)
	}
	if err := closeCredits(w, 7, &packet.ShowCredits{PlayerRuntimeID: 7, StatusType: packet.ShowCreditsStatusStart}); err != nil {
		t.Fatal(err)
	}
	if got, ok := w.sent[0].(*packet.ShowCredits); !ok || got.StatusType != packet.ShowCreditsStatusEnd {
		t.Errorf("sent %+v", w.sent)
	}
}

type recordingWriter struct{ sent []packet.Packet }

func (w *recordingWriter) WritePacket(pk packet.Packet) error {
	w.sent = append(w.sent, pk)
	return nil
}

// A unit cannot see Nether blocks, so the server must go on holding it behind
// the loading screen, where it drops every action.
func TestArriveLeavesTheNetherUnfinished(t *testing.T) {
	w := &recordingWriter{}
	if err := arrive(w, 7, &packet.ChangeDimension{Dimension: packet.DimensionNether}); err != nil {
		t.Fatal(err)
	}
	if len(w.sent) != 0 {
		t.Errorf("sent %d packets for the Nether, want none", len(w.sent))
	}
}

type tally struct{ done, outOfReach atomic.Int32 }

func (c *tally) TaskDone()       { c.done.Add(1) }
func (c *tally) TaskOutOfReach() { c.outOfReach.Add(1) }

type ends struct{ err error }

func (ends) Name() string                { return "ends" }
func (ends) Ready(belief.Snapshot) error { return nil }
func (e ends) Step(context.Context, skill.Actuator) (skill.Status, error) {
	if e.err != nil {
		return skill.Failed, e.err
	}
	return skill.Done, nil
}

func TestUnitRunnerReportsHowTasksEnd(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	outcomes := []error{nil, errors.New("cannot reach the block"), errors.New("no axe in inventory")}
	var next int
	var count tally
	runner := newUnitRunner(func(task.Template) ([]skill.Skill, error) {
		next++
		return []skill.Skill{ends{outcomes[next-1]}}, nil
	}, tracker.Snapshot, time.Minute, nopLog{}, &count)
	u := newUnit(7, tracker, blocks.New(noNames{}, 4), nil, runner, nil, &recordingConn{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runner.Run(ctx)
	u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})

	for range outcomes {
		if _, err := runner.Submit(task.Template{Template: "gather_and_deposit"}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		for _, x := range runner.List() {
			if x.State != task.Done && x.State != task.Failed {
				return false
			}
		}
		return true
	})
	waitFor(t, func() bool { return count.done.Load() == 1 && count.outOfReach.Load() == 1 })
}
