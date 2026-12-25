package main

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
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
	commands := []work.Item{{ID: uuid.New(), Kind: work.KindCommand, State: work.Queued}}
	snap := []telemetry.Status{
		{ID: "idle", Online: true, Health: &health, DayPhase: "day", Seen: at},
		{ID: "busy", Online: true, Task: &telemetry.TaskSummary{ID: "t1", Template: "craft", Skill: "smelt", Progress: 3}},
		{ID: "blocked", Online: true, Task: &telemetry.TaskSummary{ID: "t2", Template: "mine_ore", Waiting: "needs a pickaxe"}},
		{ID: "commanded", Online: true},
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
			if id == "commanded" {
				return commands, nil
			}
			return queue, nil
		})
	idle := got["idle"]
	if !idle.Online || idle.Held || idle.Degraded || idle.Waiting != oldest.String() || idle.DayPhase != "day" || !idle.Seen.Equal(at) || idle.Health == nil {
		t.Errorf("idle = %+v", idle)
	}
	if b := got["busy"]; b.Task != "t1" || b.Template != "craft" || !b.ProgressAt.Equal(at) || b.Skill != "smelt" || b.Progress != 3 || b.Waiting != "" {
		t.Errorf("busy = %+v", b)
	}
	if !got["blocked"].Blocked || got["busy"].Blocked {
		t.Errorf("blocked %+v busy %+v", got["blocked"], got["busy"])
	}
	if asked["busy"] || asked["gone"] {
		t.Errorf("queue read for a unit that cannot be waiting: %v", asked)
	}
	if !got["failed"].Held || !got["draining"].Held || !got["bare"].Degraded {
		t.Errorf("failed %+v draining %+v bare %+v", got["failed"], got["draining"], got["bare"])
	}
	if got["commanded"].Waiting != "" {
		t.Errorf("a command is not work: %+v", got["commanded"])
	}
	if got["unreadable"].Waiting != "" || !got["unreadable"].QueueUnknown || got["idle"].QueueUnknown {
		t.Errorf("an unread queue is not waiting work: %+v", got["unreadable"])
	}
}

// A pass slower than the rule's stall gap would drop every warning, so hung
// queue reads must be given up on together and read as unknown.
func TestUnitActivityBoundsTheWholeQueuePass(t *testing.T) {
	if queuePass >= time.Minute-2*insight.Tick {
		t.Fatalf("queuePass = %s leaves no room under the stall gap", queuePass)
	}
	defer func(d time.Duration) { queuePass = d }(queuePass)
	queuePass = 100 * time.Millisecond
	var snap []telemetry.Status
	for i := range 8 {
		snap = append(snap, telemetry.Status{ID: strconv.Itoa(i), Online: true})
	}
	outer, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	began := time.Now()
	got := unitActivity(outer, snap, nil,
		func(string) (lifecycle.Record, bool) { return lifecycle.Record{}, false },
		func(ctx context.Context, _ string) ([]work.Item, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the pass took %s", took)
	}
	for id, u := range got {
		if !u.QueueUnknown {
			t.Errorf("%s = %+v", id, u)
		}
	}
	if len(got) != len(snap) {
		t.Fatalf("units = %d", len(got))
	}
}
