package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

func TestPollerReadsThePlanAndNewlyFinishedTasks(t *testing.T) {
	var body atomic.Value
	answer := func(spawned bool, recent string) {
		body.Store(fmt.Sprintf(`{"state":{"spawned":%t},"plan":{"due":true},"tasks":{"recent":[%s]}}`, spawned, recent))
	}
	task := func(state, at string) string {
		return fmt.Sprintf(`{"id":%q,"state":%q,"updated":"2026-12-25T%sZ"}`, state+at, state, at)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body.Load())
	}))
	defer up.Close()
	u, err := roster.NewUnit("crew-01", "Agate", up.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := roster.New([]roster.Unit{u})
	if err != nil {
		t.Fatal(err)
	}
	p := NewPoller(&r, up.Client(), time.Second)
	poll := func() Live {
		time.Sleep(time.Millisecond)
		p.tick(context.Background())
		l, _ := p.Live("crew-01")
		return l
	}

	answer(false, task("failed", "09:00:00"))
	if l := poll(); l.PlanDue || !l.DoneAt.IsZero() {
		t.Fatalf("not spawned, nothing done: %+v", l)
	}
	answer(true, task("done", "09:01:00"))
	first := poll()
	if !first.PlanDue || first.DoneAt.IsZero() {
		t.Fatalf("spawned with a finished task: %+v", first)
	}
	// The same list again, and a task that only failed, are no new finish.
	if l := poll(); l.DoneAt != first.DoneAt {
		t.Fatalf("the same task counted twice: %v then %v", first.DoneAt, l.DoneAt)
	}
	answer(true, task("failed", "09:02:00")+","+task("done", "09:01:00"))
	if l := poll(); l.DoneAt != first.DoneAt {
		t.Fatalf("a failure counted as a finish: %v then %v", first.DoneAt, l.DoneAt)
	}
	answer(true, task("done", "09:03:00"))
	if l := poll(); !l.DoneAt.After(first.DoneAt) {
		t.Fatalf("a newer finish missed: %v then %v", first.DoneAt, l.DoneAt)
	}
}

// An older build leaves grid_held out, which must not read as a clear grid.
func TestPollerTellsAnUnreportedGridFromAClearOne(t *testing.T) {
	var body atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body.Load())
	}))
	defer up.Close()
	u, err := roster.NewUnit("crew-01", "Agate", up.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := roster.New([]roster.Unit{u})
	if err != nil {
		t.Fatal(err)
	}
	p := NewPoller(&r, up.Client(), time.Second)
	for state, want := range map[string]struct{ held, said bool }{
		`{"spawned":true}`:                   {false, false},
		`{"spawned":true,"grid_held":false}`: {false, true},
		`{"spawned":true,"grid_held":true}`:  {true, true},
	} {
		body.Store(`{"state":` + state + `}`)
		p.tick(context.Background())
		if l, _ := p.Live("crew-01"); l.GridHeld != want.held || l.GridSaid != want.said {
			t.Errorf("%s: held %v, said %v", state, l.GridHeld, l.GridSaid)
		}
	}
}
