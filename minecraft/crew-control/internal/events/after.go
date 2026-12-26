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
	// The slice is in id order: appends add to its end and nothing reorders it.
	from, found := slices.BinarySearchFunc(m.events, mark.ID, func(e Event, id int64) int { return cmp.Compare(e.ID, id) })
	if found {
		from++
	}
	return slices.Clone(m.events[from:min(from+max(limit, 0), len(m.events))]), nil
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

// After reads the database, then what memory holds: events the database has
// not taken, whether or not it still answers reads. It does not log: a live
// reader asks every second, and the writes already report the outage.
func (f *Fallback) After(ctx context.Context, m Mark, limit int) ([]Event, error) {
	var out []Event
	if p, ok := f.store().(IDReader); ok {
		// A read that fails leaves only what is held.
		if read, err := p.After(ctx, m, limit); err == nil {
			out = read
		}
	}
	held, err := f.mem.After(ctx, Mark{ID: m.Held}, limit-len(out))
	if err != nil {
		return nil, err
	}
	return append(out, held...), nil
}

// LastID is the database's newest id, or the last one known while it cannot be
// asked. It is never one memory made up: a reader that started there would be
// sent the whole table once the database answered.
func (f *Fallback) LastID(ctx context.Context) (int64, error) {
	err := ErrNoPrimary
	if p, ok := f.store().(IDReader); ok {
		var id int64
		if id, err = p.LastID(ctx); err == nil {
			f.note(id)
			return id, nil
		}
	}
	if id := f.seen.Load(); id > 0 {
		return id, nil
	}
	return 0, err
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
