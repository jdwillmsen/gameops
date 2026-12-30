package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// downStore refuses every read while down.
type downStore struct {
	work.Store
	down bool
}

func (s *downStore) OpenUnits(ctx context.Context) ([]string, error) {
	if s.down {
		return nil, errors.New("down")
	}
	return s.Store.OpenUnits(ctx)
}

func (s *downStore) Open(ctx context.Context, unit string) ([]work.Item, error) {
	if s.down {
		return nil, errors.New("down")
	}
	return s.Store.Open(ctx, unit)
}

// declaration builds a registry snapshot from unit id and world pairs.
func declaration(t *testing.T, units map[string]string) *registry.Snapshot {
	t.Helper()
	file := "worlds:\n  - {id: one, name: One, kind: lab}\n  - {id: two, name: Two, kind: lab}\nunits:\n"
	for id, world := range units {
		file += "  - {id: " + id + ", name: " + map[string]string{"crew-01": "Agate", "crew-02": "Basalt"}[id] + ", world: " + world + ", url: \"http://" + id + ":8080\"}\n"
	}
	s, err := registry.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func queued(t *testing.T, store work.Store, unit string) work.Item {
	t.Helper()
	it, err := store.Enqueue(context.Background(), unit, work.KindCommand, json.RawMessage(`{"name":"stop"}`), "op")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func wantState(t *testing.T, store work.Store, it work.Item, state string) {
	t.Helper()
	if got, err := store.Get(context.Background(), it.ID); err != nil || got.State != state {
		t.Errorf("%s item is %s, want %s (%v)", it.Unit, got.State, state, err)
	}
}

func TestReleaseRetriesUntilTheStoreAnswers(t *testing.T) {
	ctx := context.Background()
	store := &downStore{Store: work.NewMemory()}
	now := declaration(t, map[string]string{"crew-01": "one", "crew-02": "one"})
	r := newReleaser(func() *registry.Snapshot { return now }, logging.New("error"))
	taken, gone, kept := queued(t, store, "crew-01"), queued(t, store, "crew-01"), queued(t, store, "crew-02")
	if _, err := store.Apply(ctx, "crew-01", taken.ID, work.Running, 10, ""); err != nil {
		t.Fatal(err)
	}

	store.down = true
	now = declaration(t, map[string]string{"crew-02": "one"})
	r.Changed(now)
	if r.Pass(ctx, store) {
		t.Fatal("a pass against a dead store reported itself finished")
	}
	// The unit comes back before the store does: its new work is not the old.
	now = declaration(t, map[string]string{"crew-01": "one", "crew-02": "one"})
	r.Changed(now)
	time.Sleep(time.Millisecond)
	fresh := queued(t, store, "crew-01")
	store.down = false
	if !r.Pass(ctx, store) {
		t.Fatal("the retry did not finish")
	}
	wantState(t, store, taken, work.Failed)
	wantState(t, store, gone, work.Failed)
	wantState(t, store, fresh, work.Queued)
	wantState(t, store, kept, work.Queued)
}

func TestReleaseFindsUnitsRemovedWhileDown(t *testing.T) {
	store := work.NewMemory()
	gone, kept := queued(t, store, "crew-01"), queued(t, store, "crew-02")
	now := declaration(t, map[string]string{"crew-02": "one"})
	r := newReleaser(func() *registry.Snapshot { return now }, logging.New("error"))
	if !r.Pass(context.Background(), store) {
		t.Fatal("pass failed")
	}
	wantState(t, store, gone, work.Failed)
	wantState(t, store, kept, work.Queued)
}

func TestReleaseLeavesUnlistedUnitsOfAnIncompleteDeclaration(t *testing.T) {
	store := work.NewMemory()
	it := queued(t, store, "crew-09")
	now := &registry.Snapshot{}
	r := newReleaser(func() *registry.Snapshot { return now }, logging.New("error"))
	if !r.Pass(context.Background(), store) {
		t.Fatal("pass failed")
	}
	wantState(t, store, it, work.Queued)
}

// A store that answers only once openStore is ready must be swept before any
// unit can poll it.
func TestOpenStoreReleasesBeforeServing(t *testing.T) {
	now := declaration(t, map[string]string{"crew-02": "one"})
	r := newReleaser(func() *registry.Snapshot { return now }, logging.New("error"))
	r.pending["crew-09"] = time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := &work.Lazy{}
	left := make(chan int, 1)
	served.OnReady(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		left <- len(r.pending)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var world atomic.Pointer[ledger.Ledger]
		openStore(ctx, nil, r, served, &world, &atomic.Pointer[jobs.Scheduler]{}, &events.Lazy{},
			telemetry.NewPoller(roster.Roster{}, &http.Client{}, time.Second), nil, nil, nil, "", true, logging.New("error"), nil)
	}()
	select {
	case n := <-left:
		if n != 0 {
			t.Errorf("the store was served with %d releases pending", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the store never became ready")
	}
	cancel()
	<-done
}

func TestReleaseEndsAMovedUnitsWork(t *testing.T) {
	store := work.NewMemory()
	now := declaration(t, map[string]string{"crew-01": "one", "crew-02": "one"})
	r := newReleaser(func() *registry.Snapshot { return now }, logging.New("error"))
	moved, stayed := queued(t, store, "crew-01"), queued(t, store, "crew-02")
	time.Sleep(time.Millisecond)
	now = declaration(t, map[string]string{"crew-01": "two", "crew-02": "one"})
	r.Changed(now)
	if !r.Pass(context.Background(), store) {
		t.Fatal("pass failed")
	}
	wantState(t, store, moved, work.Failed)
	wantState(t, store, stayed, work.Queued)
}
