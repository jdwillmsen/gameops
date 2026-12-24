package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
)

func twoUnits(t *testing.T) (*registry.Registry, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "registry.yaml")
	declare(t, path, "crew-01", "crew-02")
	units, err := registry.Open(path, "", logging.New("error"))
	if err != nil {
		t.Fatal(err)
	}
	return units, path
}

var unitNames = map[string]string{"crew-01": "Agate", "crew-02": "Basalt"}

func declare(t *testing.T, path string, ids ...string) {
	t.Helper()
	body := "worlds:\n  - {id: crew-lab, name: Crew lab, kind: lab}\nunits:\n"
	for _, id := range ids {
		body += "  - {id: " + id + ", name: " + unitNames[id] + ", world: crew-lab, url: \"http://" + id + ":8080\"}\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func change(unit string, to lifecycle.State, reason string, at time.Time) events.Event {
	return lifecycle.Event(lifecycle.Change{Unit: unit, Name: unitNames[unit], World: "crew-lab", From: lifecycle.Failed, To: to, Reason: reason, At: at})
}

func retiredRow(unit string, at time.Time) events.Event {
	return change(unit, lifecycle.Retired, lifecycle.ReasonRetired, at)
}

func stored(t *testing.T, rows ...events.Event) *events.Memory {
	t.Helper()
	m := events.NewMemory()
	if err := m.Append(context.Background(), rows); err != nil {
		t.Fatal(err)
	}
	return m
}

func states(cs []lifecycle.Change) map[string]lifecycle.State {
	out := map[string]lifecycle.State{}
	for _, c := range cs {
		out[c.Unit] = c.To
	}
	return out
}

// A unit removed while the service was down is in no declaration and has no
// retired row; its history is the only sign of it.
func TestAUnitRemovedWhileDownIsRetired(t *testing.T) {
	now := time.Now()
	m := stored(t, change("crew-02", lifecycle.Ready, "", now.Add(-time.Hour)))
	units, path := twoUnits(t)
	declare(t, path, "crew-01")
	units.Reload()
	units.Reload()

	latest, err := latestChanges(context.Background(), m.Query, []string{"crew-01"}, logging.New("error"))
	if err != nil || states(latest)["crew-02"] != lifecycle.Ready {
		t.Fatalf("latest %+v, %v", latest, err)
	}
	var emitted []lifecycle.Change
	life := lifecycle.New(func(c lifecycle.Change) { emitted = append(emitted, c) })
	startLifecycle(life, units, latest, now)
	declared := []lifecycle.Unit{{ID: "crew-01", Name: "Agate", World: "crew-lab"}}
	for _, at := range []time.Time{now, now.Add(lifecycle.LostAfter + time.Second), now.Add(lifecycle.LostAfter + 2*time.Second)} {
		life.Tick(at, declared, true, nil)
	}
	if r, _ := life.Get("crew-02"); r.State != lifecycle.Retired {
		t.Fatalf("crew-02 is %q, emitted %+v", r.State, emitted)
	}
}

func TestLatestChangesGoByInsertionWhenTheClockSteppedBack(t *testing.T) {
	now := time.Now()
	m := stored(t,
		retiredRow("crew-02", now),
		change("crew-02", lifecycle.Requested, lifecycle.ReasonDeclared, now.Add(-time.Hour)))
	latest, err := latestChanges(context.Background(), m.Query, []string{"crew-02"}, logging.New("error"))
	if err != nil || len(latest) != 1 || latest[0].To != lifecycle.Requested {
		t.Fatalf("latest %+v, %v", latest, err)
	}
}

func TestLatestChangesReadEveryPage(t *testing.T) {
	now := time.Now()
	rows := []events.Event{retiredRow("crew-02", now.Add(-time.Hour))}
	for i := range 450 {
		rows = append(rows, change("crew-01", lifecycle.Ready, "", now.Add(time.Duration(i)*time.Second)))
	}
	latest, err := latestChanges(context.Background(), stored(t, rows...).Query, []string{"crew-01"}, logging.New("error"))
	if got := states(latest); err != nil || got["crew-02"] != lifecycle.Retired || got["crew-01"] != lifecycle.Ready {
		t.Fatalf("latest %+v, %v", got, err)
	}
}

type flakyStore struct {
	events.Store
	down atomic.Bool
	hang bool
}

func (f *flakyStore) Query(ctx context.Context, q events.Query) (events.Page, error) {
	if f.down.Load() {
		if f.hang {
			<-ctx.Done()
			return events.Page{}, ctx.Err()
		}
		return events.Page{}, errors.New("database is away")
	}
	return f.Store.Query(ctx, q)
}

// Every declared unit is served while the history cannot be read, and the
// refusal applies once it can.
func TestADownOrSlowDatabaseHoldsNoUnitBack(t *testing.T) {
	old := lifecycleRetry
	lifecycleRetry = 5 * time.Millisecond
	t.Cleanup(func() { lifecycleRetry = old })
	ready := make(chan struct{})
	close(ready)
	both := []string{"crew-01", "crew-02"}
	ids := func(units *registry.Registry) (out []string) {
		for _, u := range units.Units() {
			out = append(out, u.ID)
		}
		return out
	}
	for name, hang := range map[string]bool{"down": false, "slow": true} {
		units, _ := twoUnits(t)
		store := &flakyStore{Store: stored(t, retiredRow("crew-02", time.Now().Add(-25*time.Hour))), hang: hang}
		store.down.Store(true)
		history := &events.Lazy{}
		history.Set(store)
		life := lifecycle.New(nil)

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		restoreLifecycle(ctx, ready, life, history, units, logging.New("error"))
		cancel()
		if got := ids(units); !slices.Equal(got, both) || !units.Valid() {
			t.Fatalf("%s: units %v", name, got)
		}

		store.down.Store(false)
		restoreLifecycle(context.Background(), ready, life, history, units, logging.New("error"))
		if got := ids(units); !slices.Equal(got, both[:1]) || units.Valid() {
			t.Fatalf("%s, once read: units %v", name, got)
		}
	}
}

// Removed, retired and declared again two minutes later: the unit comes back
// and records a fresh start.
func TestARollbackStartsTheUnitsHistoryOver(t *testing.T) {
	now := time.Now()
	units, path := twoUnits(t)
	var rows []lifecycle.Change
	life := lifecycle.New(func(c lifecycle.Change) {
		units.Record(historyOf(c))
		rows = append(rows, c)
	})
	startLifecycle(life, units, nil, now.Add(-time.Hour))
	tick := func(at time.Time) {
		var declared []lifecycle.Unit
		for _, u := range units.Units() {
			declared = append(declared, lifecycle.Unit{ID: u.ID, Name: u.Name, World: u.World})
		}
		life.Tick(at, declared, true, nil)
	}
	apply := func(ids ...string) {
		declare(t, path, ids...)
		units.Reload()
		units.Reload()
	}

	tick(now)
	apply("crew-01")
	tick(now.Add(time.Second))
	if r, _ := life.Get("crew-02"); r.State != lifecycle.Retired {
		t.Fatalf("crew-02 is %q", r.State)
	}
	rows = nil
	apply("crew-01", "crew-02")
	tick(now.Add(2 * time.Minute))
	if !units.Has("crew-02") || !units.Valid() {
		t.Fatal("the rollback was refused")
	}
	if len(rows) == 0 || rows[0].Unit != "crew-02" || rows[0].To != lifecycle.Requested || rows[0].Name != "Basalt" {
		t.Fatalf("rows %+v", rows)
	}
}
