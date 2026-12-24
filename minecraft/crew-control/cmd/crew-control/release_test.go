package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

func TestReleaseRemovedEndsQueuedAndTakenWork(t *testing.T) {
	ctx := context.Background()
	store := work.NewMemory()
	queue := func(unit string) work.Item {
		it, err := store.Enqueue(ctx, unit, work.KindCommand, json.RawMessage(`{"name":"stop"}`), "op")
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	taken, waiting, other := queue("crew-01"), queue("crew-01"), queue("crew-02")
	if _, err := store.Apply(ctx, "crew-01", taken.ID, work.Running, 10, ""); err != nil {
		t.Fatal(err)
	}
	releaseRemoved(ctx, store, []string{"crew-01"}, nil, logging.New("error"))
	for _, it := range []work.Item{taken, waiting} {
		if got, err := store.Get(ctx, it.ID); err != nil || got.State != work.Failed {
			t.Errorf("item left %s (%v)", got.State, err)
		}
	}
	if got, err := store.Get(ctx, other.ID); err != nil || got.State != work.Queued {
		t.Errorf("another unit's item is %s (%v)", got.State, err)
	}
}
