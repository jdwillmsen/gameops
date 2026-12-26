package explorer

import (
	"context"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// scanCap bounds how much history a store without a snapshot is paged for
// one request: the explorer is an in-memory scan, and a month of rows would
// not fit a request's budget. The answer says when it was cut.
const scanCap = 20000

// Window narrows what a Source reads before the filter runs. A source that
// can push it down (a database) should; the in-memory one only trims.
type Window struct {
	Since, Until time.Time
}

// Loaded is what a source read. Truncated means older events were left out.
type Loaded struct {
	Events    []events.Event
	Truncated bool
}

// Source is the explorer's storage interface. The in-memory implementation
// scans; a Postgres one would translate Window and the filter into SQL.
type Source interface {
	Load(ctx context.Context, w Window) (Loaded, error)
	// The live tail reads by stored order, not by an event's own time.
	events.IDReader
}

// StoreSource reads an events.Store: in one copy when it can snapshot, and
// by paging newest-first otherwise.
type StoreSource struct{ Store events.Store }

func (s StoreSource) Load(ctx context.Context, w Window) (Loaded, error) {
	if sn, ok := s.Store.(events.Snapshotter); ok {
		if all, ok := sn.Snapshot(); ok {
			return Loaded{Events: all}, nil
		}
	}
	q := events.Query{Since: w.Since, Until: w.Until, Limit: 200}
	all, truncated, err := events.Scan(ctx, s.Store, q, scanCap/q.Limit)
	if err != nil {
		return Loaded{}, err
	}
	return Loaded{Events: all, Truncated: truncated}, nil
}

func (s StoreSource) After(ctx context.Context, m events.Mark, limit int) ([]events.Event, error) {
	r, ok := s.Store.(events.IDReader)
	if !ok {
		return nil, events.ErrUnavailable
	}
	return r.After(ctx, m, limit)
}

func (s StoreSource) LastID(ctx context.Context) (int64, error) {
	r, ok := s.Store.(events.IDReader)
	if !ok {
		return 0, events.ErrUnavailable
	}
	return r.LastID(ctx)
}
