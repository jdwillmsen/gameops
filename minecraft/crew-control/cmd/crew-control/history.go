package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
)

// historyPages bounds the read of stored lifecycle rows at start, newest
// first.
const historyPages = 1000

var (
	lifecycleRetry     = maxRetryWait
	lifecycleWarnEvery = 5 * time.Minute
	// lifecycleMu keeps a tick from handing the lifecycle a declaration read
	// before the history had been applied to it, which would start a refused
	// unit over and record it as alive.
	lifecycleMu sync.Mutex
)

func historyOf(c lifecycle.Change) registry.History {
	return registry.History{Unit: c.Unit, Name: c.Name, Retired: c.To == lifecycle.Retired, At: c.At}
}

func startLifecycle(life *lifecycle.Tracker, units *registry.Registry, latest []lifecycle.Change, now time.Time) {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	history := make([]registry.History, len(latest))
	for i, c := range latest {
		history[i] = historyOf(c)
	}
	units.Restore(history)
	life.Restore(latest, now)
}

type queryFunc = func(context.Context, events.Query) (events.Page, error)

// latestChanges is the latest change of every unit with stored history, the
// ones no longer declared included, so that a unit removed while this service
// was down is still retired.
func latestChanges(ctx context.Context, query queryFunc, declared []string, log *logging.Logger) ([]lifecycle.Change, error) {
	var rows []events.Event
	q := events.Query{Kind: lifecycle.Kind, Limit: 200}
	whole := false
	for range historyPages {
		page, err := query(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("lifecycle history: %w", err)
		}
		rows = append(rows, page.Events...)
		if page.Next == nil {
			whole = true
			break
		}
		q.Cursor = *page.Next
	}
	ids, seen := slices.Clone(declared), map[string]bool{}
	for _, id := range declared {
		seen[id] = true
	}
	for _, e := range rows {
		if !seen[e.Unit] {
			seen[e.Unit] = true
			ids = append(ids, e.Unit)
		}
	}
	if !whole {
		log.Warn("lifecycle_history_truncated", logging.Fields{"rows": len(rows),
			"effect": "a unit whose changes are all older than those read, and is not declared, is forgotten"})
		return lifecycle.Latest(ctx, query, ids)
	}
	// Insertion order, not the event's time: after the clock has stepped back,
	// a unit declared again would otherwise still read as retired.
	slices.SortFunc(rows, func(a, b events.Event) int { return cmp.Compare(b.ID, a.ID) })
	return lifecycle.Latest(ctx, newest(rows), ids)
}

// newest answers lifecycle's reads from rows already held, in their order.
func newest(rows []events.Event) queryFunc {
	return func(_ context.Context, q events.Query) (events.Page, error) {
		var page events.Page
		for _, e := range rows {
			if (q.Unit != "" && e.Unit != q.Unit) || (q.ReasonCode != "" && e.ReasonCode != q.ReasonCode) {
				continue
			}
			page.Events = append(page.Events, e)
			if q.Unit != "" {
				break
			}
		}
		return page, nil
	}
}
