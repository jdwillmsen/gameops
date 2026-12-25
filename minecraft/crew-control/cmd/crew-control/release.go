package main

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// declaredIn reports whether a unit may still be acted for. CREW_UNITS leaves
// out units scaled to nothing, so only a registry file's silence counts.
func declaredIn(s *registry.Snapshot, unit string) bool {
	return !s.Complete || s.Roster.Has(unit)
}

// releaser fails the open work of units that left the registry or moved to
// another world. Nothing else would end a removed unit's work, and a moved
// unit would carry out old coordinates in its new world. It keeps trying until
// the store has taken every change.
type releaser struct {
	snapshot func() *registry.Snapshot
	log      *logging.Logger
	wake     chan struct{}
	// after, when set, holds back every release until it is closed: until the
	// history is read, a removal may yet turn out to be one too many.
	after <-chan struct{}

	mu   sync.Mutex
	last *registry.Snapshot
	// pending holds, for each unit removed or moved, when that happened:
	// work queued after it belongs to the unit as it is now.
	pending map[string]time.Time
	held    bool
	failing bool
}

func newReleaser(snapshot func() *registry.Snapshot, log *logging.Logger) *releaser {
	return &releaser{snapshot: snapshot, log: log, wake: make(chan struct{}, 1),
		last: snapshot(), pending: map[string]time.Time{}}
}

func (r *releaser) declared(unit string) bool {
	return !closed(r.after) || declaredIn(r.snapshot(), unit)
}

func releaserFor(units *registry.Registry, log *logging.Logger) *releaser {
	r := newReleaser(units.Snapshot, log)
	r.after = units.HistoryRead()
	units.OnChange(r.Changed)
	return r
}

// stillDeclared is declaredIn once the history has been read. Until then a
// unit missing from the declaration may yet turn out to be held, so nothing may
// treat it as gone.
func stillDeclared(units *registry.Registry, unit string) bool {
	return !closed(units.HistoryRead()) || declaredIn(units.Snapshot(), unit)
}

// alertsFor is the alert engine reading the declaration the way jobs do.
func alertsFor(units *registry.Registry, cfg alerts.Config, now time.Time) *alerts.Engine {
	e := alerts.NewEngine(cfg, now)
	e.Declared = func(id string) bool { return stillDeclared(units, id) }
	return e
}

// closed reports whether ch is closed. A nil channel stands for one that needs
// no waiting.
func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return ch == nil
	}
}

// Changed notes which units the new declaration removed or moved. It does not
// touch the store, which a reload must not wait on.
func (r *releaser) Changed(next *registry.Snapshot) {
	now := time.Now()
	r.mu.Lock()
	switch {
	// A declaration turned incomplete is one held for losing too many units,
	// and none of its removals may be acted on.
	case r.last.Complete && !next.Complete:
		clear(r.pending)
		r.held = true
	// The world CREW_UNITS implies is a guess, so leaving it is not a move.
	case r.last.Complete || r.held:
		for _, u := range r.last.Roster.Units() {
			if n, ok := next.Roster.Get(u.ID); !ok || n.World != u.World {
				r.pending[u.ID] = now
			}
		}
	default:
		for _, u := range r.last.Roster.Units() {
			if !next.Roster.Has(u.ID) {
				r.pending[u.ID] = now
			}
		}
	}
	r.held = r.held && !next.Complete
	r.last = next
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Pass releases what it can and reports whether nothing is left to do. It also
// looks for open work of undeclared units, which is how a removal made while
// this service was down is noticed.
func (r *releaser) Pass(ctx context.Context, store work.Store) bool {
	if !closed(r.after) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	r.mu.Lock()
	todo := maps.Clone(r.pending)
	r.mu.Unlock()

	var failed error
	if r.snapshot().Complete {
		open, err := store.OpenUnits(ctx)
		if err != nil {
			failed = err
		}
		for _, unit := range open {
			if _, ok := todo[unit]; !ok && !r.declared(unit) {
				todo[unit] = time.Time{}
			}
		}
	}
	for unit, since := range todo {
		n, err := r.release(ctx, store, unit, since)
		if n > 0 {
			r.log.Info("removed_unit_released", logging.Fields{"unit": unit, "items": n})
		}
		r.mu.Lock()
		switch {
		case err != nil:
			failed = err
		case r.pending[unit].Equal(since):
			delete(r.pending, unit)
		}
		r.mu.Unlock()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if failed != nil && !r.failing {
		r.log.Warn("removed_unit_release_failed", logging.Fields{"error": failed.Error(), "effect": "retrying"})
	}
	r.failing = failed != nil
	return failed == nil
}

func (r *releaser) release(ctx context.Context, store work.Store, unit string, since time.Time) (int, error) {
	items, err := store.Open(ctx, unit)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		// An undeclared unit can have no work worth keeping, whenever it was
		// queued.
		if r.declared(unit) && it.Created.After(since) {
			continue
		}
		if _, err := store.Apply(ctx, unit, it.ID, work.Failed, it.Progress, jobs.ReasonUnitRemoved); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Run passes at start and after each change, backing off while the store
// refuses, until ctx ends.
func (r *releaser) Run(ctx context.Context, store work.Store, sched func() *jobs.Scheduler) {
	wait := time.Second
	after := r.after
	for {
		var retry <-chan time.Time
		if r.Pass(ctx, store) {
			wait = time.Second
			if s := sched(); s != nil {
				s.Wake()
			}
		} else {
			retry = time.After(wait)
			wait = min(wait*2, maxRetryWait)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-retry:
		case <-after:
			// Once, since a closed channel is always ready.
			after = nil
		}
	}
}
