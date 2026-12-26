package events

import (
	"cmp"
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
)

// heldBase keeps the ids of events held in memory apart from the database's,
// which would take centuries to reach it. A browser holds integers exactly up
// to 1<<53.
const heldBase int64 = 1 << 52

// Held reports whether id was made up while the database was away. The event
// gets another once it is written back.
func Held(id int64) bool { return id >= heldBase }

// Mark is how far a live reader has read: the database's ids and the held
// ones are separate runs, and neither says anything about the other.
type Mark struct{ ID, Held int64 }

// IDReader reads by the order events were stored, whatever their own time
// says, which is how a live reader asks for what is new: a late post carries
// an old time.
type IDReader interface {
	// After returns up to limit events past the mark, lowest id first.
	After(ctx context.Context, m Mark, limit int) ([]Event, error)
	// LastID is the highest id stored, 0 for an empty store.
	LastID(ctx context.Context) (int64, error)
}

var (
	_ IDReader = (*Memory)(nil)
	_ IDReader = (*Postgres)(nil)
	_ IDReader = (*Fallback)(nil)
	_ IDReader = (*Lazy)(nil)
)

func (m *Memory) After(_ context.Context, mark Mark, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	for _, e := range m.events {
		if e.ID > mark.ID {
			out = append(out, e)
		}
	}
	// A trim leaves the slice in time order.
	slices.SortFunc(out, func(a, b Event) int { return cmp.Compare(a.ID, b.ID) })
	return out[:min(limit, len(out))], nil
}

func (m *Memory) LastID(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextID, nil
}

func (p *Postgres) After(ctx context.Context, m Mark, limit int) ([]Event, error) {
	ext := p.extended(ctx)
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT `+columns(ext)+` FROM `+eventTable+` WHERE id > $1 ORDER BY id LIMIT $2`, m.ID, limit)
	if err != nil {
		return nil, wrap(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) { return scan(r, ext) })
	return out, wrap(err)
}

func (p *Postgres) LastID(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var id int64
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM `+eventTable).Scan(&id)
	return id, wrap(err)
}

// After reads the database, and what memory holds while it cannot be read.
// It does not log: a live reader asks every second, and the writes already
// report the outage.
func (f *Fallback) After(ctx context.Context, m Mark, limit int) ([]Event, error) {
	if p, ok := f.store().(IDReader); ok {
		if out, err := p.After(ctx, m, limit); err == nil {
			return out, nil
		}
	}
	return f.mem.After(ctx, Mark{ID: m.Held}, limit)
}

// LastID is the database's alone: a reader that started from an id memory
// made up would be sent the whole table once the database answered.
func (f *Fallback) LastID(ctx context.Context) (int64, error) {
	p, ok := f.store().(IDReader)
	if !ok {
		return 0, ErrNoPrimary
	}
	return p.LastID(ctx)
}

func (l *Lazy) idReader() (IDReader, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	r, ok := s.(IDReader)
	if !ok {
		return nil, ErrUnavailable
	}
	return r, nil
}

func (l *Lazy) After(ctx context.Context, m Mark, limit int) ([]Event, error) {
	r, err := l.idReader()
	if err != nil {
		return nil, err
	}
	return r.After(ctx, m, limit)
}

func (l *Lazy) LastID(ctx context.Context) (int64, error) {
	r, err := l.idReader()
	if err != nil {
		return 0, err
	}
	return r.LastID(ctx)
}
