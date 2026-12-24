package main

import (
	"context"
	"math/rand"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/afk"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
)

// An AFK bot's whole job is to stay where it is, and two separate things hold
// it there: the settings idle mode forces off, and the reflex that replaces
// life. Each is checked without the other, so that losing either one fails.

// Life itself runs here, built from idle mode's own settings, as it would if
// the unit were ever handed it.
func TestIdleSettingsAloneKeepAUnitPutAtDusk(t *testing.T) {
	t.Setenv("MC_HOST", "example.invalid")
	t.Setenv("MC_USERNAME", "crew")
	t.Setenv("CREW_MODE", "idle")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	staysPutAtDusk(t, lifeConfig(cfg, blocks.New(noNames{}, 4)), func(lf *life.Life, _ *belief.Tracker) (task.Reflex, *afk.Reflex) {
		return lf, nil
	})
}

// Life underneath has a working unit's settings and night shelter, the worst
// case: only the idle reflex standing in for it keeps the unit still.
func TestIdleReflexAloneKeepsAUnitPutAtDusk(t *testing.T) {
	t.Setenv("MC_HOST", "example.invalid")
	t.Setenv("MC_USERNAME", "crew")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	lc := lifeConfig(cfg, blocks.New(noNames{}, 4))
	lc.NightShelter = true
	staysPutAtDusk(t, lc, func(lf *life.Life, tracker *belief.Tracker) (task.Reflex, *afk.Reflex) {
		idle := newIdleReflex(config.Config{Mode: config.ModeIdle}, tracker, lf, idleLog{})
		return unitReflex(lf, idle), idle
	})
}

// staysPutAtDusk runs a unit through dusk with a zombie beside it, which a
// unit free to act would fight, and requires that it only stands there.
func staysPutAtDusk(t *testing.T, lc life.Config, reflex func(*life.Life, *belief.Tracker) (task.Reflex, *afk.Reflex)) {
	t.Helper()
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	tracker.SetUniqueID(-7)
	conn := &recordingConn{}
	world := blocks.New(noNames{}, 4)
	lc.World = world
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	lf := life.New(lc, world, tracker.Snapshot, nopLog{}, rand.New(rand.NewSource(1)))
	rf, idle := reflex(lf, tracker)
	runner.SetReflex(rf)
	u := newUnit(7, tracker, world, nil, runner, lf, conn)
	if idle != nil {
		idle.Begin(7, -7)
		u.afk = idle
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go runner.Run(ctx)
	_ = u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})
	_ = u.apply(&packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeInitializeRegistry,
		Clocks: []protocol.WorldClockData{{ID: 1, Name: "minecraft:overworld", Time: 13000}}})
	if got := tracker.Snapshot().Env.DayPhase; got != belief.PhaseDusk {
		t.Fatalf("phase = %q, want dusk", got)
	}
	_ = u.apply(&packet.AddActor{EntityUniqueID: 50, EntityRuntimeID: 50, EntityType: "minecraft:zombie", Position: mgl32.Vec3{5, 100, 5}})
	waitFor(t, func() bool { return conn.countInputs() >= 40 })

	conn.mu.Lock()
	defer conn.mu.Unlock()
	var first *packet.PlayerAuthInput
	for _, pk := range conn.out {
		switch p := pk.(type) {
		case *packet.InventoryTransaction, *packet.PlayerAction, *packet.MobEquipment, *packet.ItemStackRequest:
			t.Fatalf("the idle unit acted at dusk: %T %+v", p, p)
		case *packet.PlayerAuthInput:
			if first == nil {
				first = p
			}
			acts, _ := p.BlockActions.Value()
			if p.Position != first.Position || len(acts) != 0 {
				t.Fatalf("the idle unit moved or dug: %v then %v, %+v", first.Position, p.Position, acts)
			}
		}
	}
}
