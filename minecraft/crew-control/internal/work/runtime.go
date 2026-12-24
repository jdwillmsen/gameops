package work

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Timed is a store that can say how long finished items ran: from the unit's
// first report of running to its report of done. An item missing from the
// answer has no known run time, which is not the same as none.
type Timed interface {
	RunTimes(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]time.Duration, error)
}

var (
	_ Timed = (*Memory)(nil)
	_ Timed = (*Postgres)(nil)
	_ Timed = (*Lazy)(nil)
)

func (m *Memory) RunTimes(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]time.Duration, error) {
	want := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[uuid.UUID]time.Duration{}
	for _, it := range m.items {
		if want[it.ID] && it.State == Done && !it.ranAt.IsZero() {
			out[it.ID] = it.Updated.Sub(it.ranAt)
		}
	}
	return out, nil
}

// The event trail already holds both moments, so no column records them.
func (p *Postgres) RunTimes(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `
		SELECT work_id, EXTRACT(EPOCH FROM
			min(at) FILTER (WHERE state = 'done') - min(at) FILTER (WHERE state = 'running'))::float8
		FROM `+eventTable+` WHERE work_id = ANY($1) GROUP BY work_id`, ids)
	if err != nil {
		return nil, p.wrap(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Duration{}
	for rows.Next() {
		var (
			id   uuid.UUID
			secs *float64
		)
		if err := rows.Scan(&id, &secs); err != nil {
			return nil, p.wrap(err)
		}
		if secs != nil && *secs >= 0 {
			out[id] = time.Duration(*secs * float64(time.Second))
		}
	}
	return out, p.wrap(rows.Err())
}

func (l *Lazy) RunTimes(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]time.Duration, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	if t, ok := s.(Timed); ok {
		return t.RunTimes(ctx, ids)
	}
	return nil, nil
}
