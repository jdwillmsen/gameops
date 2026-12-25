package main

import (
	"context"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// lost is units with stored history that a file of crew-01 and crew-02 lacks.
var lost = []string{"crew-03", "crew-04", "crew-05", "crew-06"}

// A file that lost units while the service was down, seen at start: the
// releaser passes before the history is read and again after it.
func TestAStartThatWouldDropTooManyRetiresAndFailsNothing(t *testing.T) {
	ctx := context.Background()
	units, _ := twoUnits(t)
	store := work.NewMemory()
	release := releaserFor(units, logging.New("error"))
	var items []work.Item
	rows := []events.Event{}
	for _, id := range lost {
		items = append(items, queued(t, store, id))
		rows = append(rows, change(id, lifecycle.Ready, lifecycle.ReasonDeclared, time.Now()))
	}
	check := func() {
		t.Helper()
		if !release.Pass(ctx, store) {
			t.Fatal("the pass failed")
		}
		for _, it := range items {
			wantState(t, store, it, work.Queued)
		}
	}
	check()

	history := stored(t, rows...)
	latest, err := latestChanges(ctx, history.Query, []string{"crew-01", "crew-02"}, logging.New("error"))
	if err != nil {
		t.Fatal(err)
	}
	var moved []lifecycle.Change
	life := lifecycle.New(func(c lifecycle.Change) {
		units.Record(historyOf(c))
		moved = append(moved, c)
	})
	startLifecycle(life, units, latest, time.Now().Add(-time.Hour))
	check()

	var declared []lifecycle.Unit
	for _, u := range units.Units() {
		declared = append(declared, lifecycle.Unit{ID: u.ID, Name: u.Name, World: u.World})
	}
	for _, after := range []time.Duration{0, time.Hour} {
		life.Tick(time.Now().Add(after), declared, units.Snapshot().Complete, nil)
	}
	for _, c := range moved {
		if c.To == lifecycle.Retired {
			t.Errorf("%s was retired", c.Unit)
		}
	}
	if units.Valid() || len(units.Units()) != 2 {
		t.Errorf("valid %v with %d units", units.Valid(), len(units.Units()))
	}
}

// Within the limit a removal made while down is still released, once the
// history has been read.
func TestAStartDroppingAFewReleasesAfterTheHistory(t *testing.T) {
	ctx := context.Background()
	units, _ := twoUnits(t)
	store := work.NewMemory()
	release := releaserFor(units, logging.New("error"))
	item := queued(t, store, "crew-03")
	release.Pass(ctx, store)
	wantState(t, store, item, work.Queued)
	startLifecycle(lifecycle.New(func(lifecycle.Change) {}), units, nil, time.Now())
	release.Pass(ctx, store)
	wantState(t, store, item, work.Failed)
}

func TestTheReleaserWakesWhenTheHistoryIsRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	units, _ := twoUnits(t)
	store := work.NewMemory()
	release := releaserFor(units, logging.New("error"))
	item := queued(t, store, "crew-03")
	passed := make(chan struct{}, 8)
	go release.Run(ctx, store, func() *jobs.Scheduler { passed <- struct{}{}; return nil })
	// The first pass is over before the history is read, so only the wake can
	// bring another.
	<-passed
	wantState(t, store, item, work.Queued)
	units.Restore(nil)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got, err := store.Get(ctx, item.ID); err == nil && got.State == work.Failed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never released")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Until the history is read nothing knows that a unit is gone for good, so the
// job scheduler and the alerts must take every unit as declared.
func TestEveryUnitReadsAsDeclaredUntilTheHistoryIsRead(t *testing.T) {
	units, _ := twoUnits(t)
	release := releaserFor(units, logging.New("error"))
	for name, declared := range map[string]func(string) bool{
		"jobs":   release.declared,
		"alerts": func(id string) bool { return stillDeclared(units, id) },
	} {
		if !declared("crew-09") {
			t.Errorf("%s: crew-09 is undeclared before the history", name)
		}
	}
	units.Restore(nil)
	if release.declared("crew-09") || stillDeclared(units, "crew-09") || !release.declared("crew-01") {
		t.Error("the declaration does not decide after the history")
	}
}

func TestAlertsTreatEveryUnitAsDeclaredUntilTheHistoryIsRead(t *testing.T) {
	units, _ := twoUnits(t)
	engine := alertsFor(units, alerts.Config{}, time.Now())
	if !engine.Declared("crew-09") {
		t.Fatal("an unlisted unit reads as gone before the history is read")
	}
	units.Restore(nil)
	if engine.Declared("crew-09") || !engine.Declared("crew-01") {
		t.Fatal("not what is declared, once the history is read")
	}
}

// A removal made before the history is read is not released when the history
// then holds the declaration.
func TestAHeldDeclarationDropsReleasesNotYetMade(t *testing.T) {
	ctx := context.Background()
	units, path := twoUnits(t)
	store := work.NewMemory()
	release := releaserFor(units, logging.New("error"))
	item := queued(t, store, "crew-02")
	declare(t, path, "crew-01")
	units.Reload()
	units.Reload()
	release.Pass(ctx, store)
	wantState(t, store, item, work.Queued)
	var history []registry.History
	for _, id := range lost {
		history = append(history, registry.History{Unit: id, At: time.Now()})
	}
	units.Restore(history)
	release.Pass(ctx, store)
	wantState(t, store, item, work.Queued)
}
