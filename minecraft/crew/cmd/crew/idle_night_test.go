package main

import (
	"context"
	"math/rand"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
)

// An AFK bot's whole job is to stay where it is. Night shelter is switched on
// in the life underneath, the worst case, to show the idle reflex never asks
// it what to do with the dark.
func TestIdleUnitStaysPutAtDusk(t *testing.T) {
	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	tracker.SetUniqueID(-7)
	conn := &recordingConn{}
	world := blocks.New(noNames{}, 4)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	lf := life.New(life.Config{NightShelter: true, World: world}, world, tracker.Snapshot, nopLog{}, rand.New(rand.NewSource(1)))
	idle := newIdleReflex(config.Config{Mode: config.ModeIdle}, tracker, lf, idleLog{})
	runner.SetReflex(unitReflex(lf, idle))
	u := newUnit(7, tracker, world, nil, runner, lf, conn)
	idle.Begin(7, -7)
	u.afk = idle
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go runner.Run(ctx)
	_ = u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})
	_ = u.apply(&packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeInitializeRegistry,
		Clocks: []protocol.WorldClockData{{ID: 1, Name: "minecraft:overworld", Time: 13000}}})
	if got := tracker.Snapshot().Env.DayPhase; got != belief.PhaseDusk {
		t.Fatalf("phase = %q, want dusk", got)
	}
	waitFor(t, func() bool { return conn.countInputs() >= 40 })

	conn.mu.Lock()
	defer conn.mu.Unlock()
	var first *packet.PlayerAuthInput
	for _, pk := range conn.out {
		switch p := pk.(type) {
		case *packet.InventoryTransaction, *packet.PlayerAction, *packet.MobEquipment, *packet.ItemStackRequest:
			t.Fatalf("the idle unit acted on the night: %T %+v", p, p)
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
