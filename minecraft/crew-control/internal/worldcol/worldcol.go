// Package worldcol says whether the schema records which world a row came
// from, and which world that is for a unit.
package worldcol

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

// The migration that adds the columns can be applied while crew-control runs,
// so their absence is rechecked this often.
var every = time.Minute

// A failed probe is retried sooner than a missing column, but not on every
// call: the query holds the mutex, and a down database would stall every
// store behind a timeout.
var retry = 5 * time.Second

var timeout = 5 * time.Second

// Probe is what every store on one pool shares.
type Probe struct {
	pool *pgxpool.Pool

	mu      sync.Mutex
	present bool
	checked time.Time
	failed  error
	timeout time.Duration
	retry   time.Duration
	worldOf func(unit string) string
	found   func()
}

var probes sync.Map

func For(pool *pgxpool.Pool) *Probe {
	p, _ := probes.LoadOrStore(pool, &Probe{pool: pool})
	return p.(*Probe)
}

// Configure sets how a unit's world is read and what to call, once, when the
// columns are first seen.
func (p *Probe) Configure(worldOf func(string) string, found func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.worldOf, p.found = worldOf, found
}

// Invalidate lets a running store observe a schema change immediately.
func (p *Probe) Invalidate() {
	p.mu.Lock()
	p.checked = time.Time{}
	p.failed = nil
	p.mu.Unlock()
}

// TestingTimeouts shortens this probe's wait and failure cache so a store
// test can force a timeout without changing the process-wide defaults.
func (p *Probe) TestingTimeouts(probeTimeout, failRetry time.Duration) {
	p.mu.Lock()
	p.timeout, p.retry = probeTimeout, failRetry
	p.mu.Unlock()
}

func (p *Probe) wait() time.Duration {
	if p.timeout != 0 {
		return p.timeout
	}
	return timeout
}

func (p *Probe) failRetry() time.Duration {
	if p.retry != 0 {
		return p.retry
	}
	return retry
}

// Present reports whether the tables have their world column. A probe that
// fails is an error, so a caller can tell it from a schema with no world
// columns. It queries the pool, so it must not be called while holding a
// transaction.
func (p *Probe) Present(ctx context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.present {
		return true, nil
	}
	if p.failed != nil && time.Since(p.checked) < p.failRetry() {
		return false, p.failed
	}
	if p.failed == nil && !p.checked.IsZero() && time.Since(p.checked) < every {
		return p.present, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	qctx, cancel := context.WithTimeout(ctx, p.wait())
	defer cancel()
	// One migration adds all seven, so fewer is a schema nothing should
	// write a world into.
	var present bool
	err := p.pool.QueryRow(qctx, `SELECT count(*) = 7 FROM information_schema.columns
		WHERE table_schema = 'minecraft' AND column_name = 'world' AND table_name IN
		('crew_work', 'crew_event', 'crew_position', 'crew_alert', 'crew_job', 'crew_place', 'crew_stock')`).Scan(&present)
	if err != nil {
		// A caller that gave up is not a schema answer and must not stall
		// the next caller behind the retry window.
		if ctx.Err() != nil {
			return false, err
		}
		p.checked = time.Now()
		p.present = false
		p.failed = err
		return false, err
	}
	p.checked = time.Now()
	p.failed = nil
	p.present = present
	if p.present && p.found != nil {
		p.found()
	}
	return p.present, nil
}

// Of is the world unit plays in, the default one when nothing says.
func (p *Probe) Of(unit string) string {
	p.mu.Lock()
	f := p.worldOf
	p.mu.Unlock()
	if f != nil {
		if w := f(unit); w != "" {
			return w
		}
	}
	return roster.DefaultWorld
}

// Add extends an INSERT with unit's world when present: the text to append to
// its column list and to its values, and the arguments with the world added.
func (p *Probe) Add(present bool, unit string, args ...any) (column, value string, out []any) {
	if !present {
		return "", "", args
	}
	args = append(args, p.Of(unit))
	return ", world", fmt.Sprintf(", $%d", len(args)), args
}
