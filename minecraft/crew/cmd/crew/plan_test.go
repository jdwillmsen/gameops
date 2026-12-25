package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/statusapi"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
)

func TestTheStatusAPIReportsTheRunningPlan(t *testing.T) {
	const plan = `[{"template":"goto","to":{"x":0,"y":64,"z":0}}]`
	body := func(cfg config.Config, holder *atomic.Pointer[task.Planner]) string {
		h := statusapi.Handler(belief.New(time.Now), "dev", statusapi.Unit{}, nil, planOptions(nil, cfg, holder)...)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/state", nil))
		return rec.Body.String()
	}
	var holder atomic.Pointer[task.Planner]
	for name, cfg := range map[string]config.Config{
		"no plan":      {},
		"an idle unit": {WorkPlan: plan, Mode: config.ModeIdle},
	} {
		if got := body(cfg, &holder); strings.Contains(got, `"plan"`) {
			t.Errorf("%s reports one: %s", name, got)
		}
	}
	cfg := config.Config{WorkPlan: plan}
	if got := body(cfg, &holder); !strings.Contains(got, `"plan":{"due":false}`) {
		t.Fatalf("before the plan runs: %s", got)
	}

	steps, err := task.ParsePlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	runner := newUnitRunner(func(task.Template) ([]skill.Skill, error) { return nil, nil },
		belief.New(time.Now).Snapshot, time.Minute, logAdapter{logging.New("error")}, nil)
	planner := task.NewPlanner(runner, steps)
	// Ended already, so only this test steps the planner.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runPlanner(ctx, &holder, planner)
	planner.Step()
	if got := body(cfg, &holder); !strings.Contains(got, `"plan":{"due":true}`) {
		t.Fatalf("with the plan running: %s", got)
	}
}
