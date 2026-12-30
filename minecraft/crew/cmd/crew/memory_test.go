package main

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/memory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

// The record keeps nothing until the session has named the world.
func TestASessionNamesTheWorldToTheMemory(t *testing.T) {
	server := startNetherNetWorld(t, 0)
	cfg := netherNetConfig(t, server.url)
	log := logging.New("")
	path := filepath.Join(t.TempDir(), "memory.json")
	remembered := openMemory(path, log)

	tracker := belief.New(time.Now)
	world := blocks.New(newDecoder(log), storedSubChunks(cfg.ViewDistance))
	lf := life.New(lifeConfig(cfg, world), world, tracker.Snapshot, logAdapter{log}, rand.New(rand.NewSource(1)))
	runner := newUnitRunner(func(task.Template) ([]skill.Skill, error) { return nil, nil },
		tracker.Snapshot, time.Minute, logAdapter{log}, lf)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	spawned := false
	err := session(ctx, cfg, authn{identity: login.IdentityData{DisplayName: "crew-01"}}, tracker, world, nil, runner,
		nil, remembered, lf, nil, nil, func(context.Context, string) {}, func() { spawned = true; cancel() }, nil, nil, log)
	if !spawned {
		t.Fatalf("never spawned: %v", err)
	}

	if err := remembered.RememberBed(memory.Bed{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var worlds map[string]any
	if err := json.Unmarshal(raw, &worlds); err != nil || len(worlds) != 1 {
		t.Fatalf("record = %s, %v", raw, err)
	}
	for name := range worlds {
		if !strings.HasPrefix(name, server.url+"/") {
			t.Errorf("world = %q, want one under %q", name, server.url)
		}
	}
}
