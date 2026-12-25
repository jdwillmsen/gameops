package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

func TestUnitActivity(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	health := float32(20)
	oldest, newest := uuid.New(), uuid.New()
	queue := []work.Item{
		{ID: uuid.New(), Kind: work.KindCommand, State: work.Queued},
		{ID: newest, Kind: work.KindTask, State: work.Queued},
		{ID: oldest, Kind: work.KindTask, State: work.Delivered},
		{ID: uuid.New(), Kind: work.KindTask, State: work.Running},
	}
	snap := []telemetry.Status{
		{ID: "idle", Online: true, Health: &health, DayPhase: "day", Seen: at},
		{ID: "busy", Online: true, Task: &telemetry.TaskSummary{ID: "t1", Template: "craft"}},
		{ID: "gone"},
		{ID: "failed", Online: true},
		{ID: "draining", Online: true},
		{ID: "bare", Online: true},
		{ID: "unreadable", Online: true},
	}
	records := map[string]lifecycle.Record{
		"idle":     {State: lifecycle.Ready},
		"failed":   {State: lifecycle.Failed},
		"draining": {State: lifecycle.Draining},
		"bare":     {State: lifecycle.Working, Degraded: "kit_no_path"},
	}
	asked := map[string]bool{}
	got := unitActivity(context.Background(), snap, map[string]time.Time{"busy": at},
		func(id string) (lifecycle.Record, bool) { r, ok := records[id]; return r, ok },
		func(_ context.Context, id string) ([]work.Item, error) {
			asked[id] = true
			if id == "unreadable" {
				return nil, errors.New("database away")
			}
			return queue, nil
		})
	idle := got["idle"]
	if !idle.Online || idle.Held || idle.Degraded || idle.Waiting != oldest.String() || idle.DayPhase != "day" || !idle.Seen.Equal(at) || idle.Health == nil {
		t.Errorf("idle = %+v", idle)
	}
	if b := got["busy"]; b.Task != "t1" || b.Template != "craft" || !b.ProgressAt.Equal(at) || b.Waiting != "" {
		t.Errorf("busy = %+v", b)
	}
	if asked["busy"] || asked["gone"] {
		t.Errorf("queue read for a unit that cannot be waiting: %v", asked)
	}
	if !got["failed"].Held || !got["draining"].Held || !got["bare"].Degraded {
		t.Errorf("failed %+v draining %+v bare %+v", got["failed"], got["draining"], got["bare"])
	}
	if got["unreadable"].Waiting != "" {
		t.Errorf("an unread queue is not waiting work: %+v", got["unreadable"])
	}
}
