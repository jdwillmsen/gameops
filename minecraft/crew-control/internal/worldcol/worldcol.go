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

const timeout = 5 * time.Second

// Probe is what every store on one pool shares.
type Probe struct {
	pool *pgxpool.Pool

	mu      sync.Mutex
	present bool
	checked time.Time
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
	p.mu.Unlock()
}

// Present reports whether the tables have their world column. A probe that
// fails counts as "no": a row written without the column takes its default.
// It queries the pool, so it must not be called while holding a transaction.
func (p *Probe) Present(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.present || (!p.checked.IsZero() && time.Since(p.checked) < every) {
		return p.present
	}
	p.checked = time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// One migration adds all seven, so fewer is a schema nothing should
	// write a world into.
	err := p.pool.QueryRow(ctx, `SELECT count(*) = 7 FROM information_schema.columns
		WHERE table_schema = 'minecraft' AND column_name = 'world' AND table_name IN
		('crew_work', 'crew_event', 'crew_position', 'crew_alert', 'crew_job', 'crew_place', 'crew_stock')`).Scan(&p.present)
	if err != nil {
		p.present = false
	}
	if p.present && p.found != nil {
		p.found()
	}
	return p.present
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
