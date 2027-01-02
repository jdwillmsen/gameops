package ledger

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/worldcol"
)

// worldPlaces is a ledger that can say which places are in one world.
type worldPlaces interface {
	PlacesIn(ctx context.Context, world string) ([]Place, error)
}

func (p *Postgres) PlacesIn(ctx context.Context, world string) ([]Place, error) {
	present, err := worldcol.For(p.pool).Present(ctx)
	if err != nil {
		return nil, wrap(err)
	}
	if !present {
		return nil, fmt.Errorf("%w: the world filter needs the world schema", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT `+placeColumns+` FROM `+placeTable+` WHERE world = $1 ORDER BY id`, world)
	if err != nil {
		return nil, wrap(err)
	}
	ps, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Place, error) { return scanPlace(r) })
	return ps, wrap(err)
}

// PlacesIn takes a place's world from the unit that last saw it, and the
// default world for one no unit has seen.
func (m *Memory) PlacesIn(_ context.Context, world string) ([]Place, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.WorldOf == nil {
		return nil, fmt.Errorf("%w: the world filter needs the database", ErrInvalid)
	}
	return slices.DeleteFunc(m.sorted(), func(p Place) bool {
		in := roster.DefaultWorld
		for _, s := range m.stock[p.ID] {
			in = m.WorldOf(s.Unit)
		}
		return in != world
	}), nil
}
