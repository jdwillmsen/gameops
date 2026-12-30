package ledger

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

const (
	claimTable = "minecraft.crew_stock_claim"
	leaseTable = "minecraft.crew_chest_lease"

	undefinedTable = "42P01"
)

// PostgresClaims keeps protected stock in the shared database. The migration
// for its tables ships apart from this service, so every call first finds out
// whether they are there and answers chestclaim.ErrOff when they are not.
type PostgresClaims struct {
	db      *Postgres
	present atomic.Bool
}

var _ chestclaim.Store = (*PostgresClaims)(nil)

func NewPostgresClaims(pool *pgxpool.Pool) *PostgresClaims {
	return &PostgresClaims{db: NewPostgres(pool)}
}

// inTx runs fn once the tables are known to exist. Only the catalog saying so
// makes them absent: a failure to ask is an error like any other, since claims
// that cannot be read may still exist.
func (p *PostgresClaims) inTx(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	err := p.db.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if !p.present.Load() {
			var there bool
			if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL AND to_regclass($2) IS NOT NULL`,
				claimTable, leaseTable).Scan(&there); err != nil {
				return err
			}
			if !there {
				return chestclaim.ErrOff
			}
			p.present.Store(true)
		}
		return fn(ctx, tx)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == undefinedTable {
		// Asked again next time, when the catalog decides.
		p.present.Store(false)
	}
	return err
}

func live(now time.Time) time.Time { return now.Add(-chestclaim.MaxUnseen) }

func (p *PostgresClaims) Begin(ctx context.Context, v chestclaim.Visit, now time.Time, gone []string) (map[string]int, bool, error) {
	var (
		floor map[string]int
		busy  bool
	)
	if gone == nil {
		gone = []string{}
	}
	err := p.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// The conflicting row is what serialises two units: the second waits
		// for the first to commit and then finds the chest leased.
		var holder string
		err := tx.QueryRow(ctx, `INSERT INTO `+leaseTable+` AS l (world, chest_id, unit_id, expires_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (world, chest_id) DO UPDATE SET unit_id = EXCLUDED.unit_id, expires_at = EXCLUDED.expires_at
			WHERE l.unit_id = EXCLUDED.unit_id OR l.expires_at <= $5
			RETURNING unit_id`,
			v.World, v.Chest.ID(), v.Unit, now.Add(chestclaim.LeaseTTL), now).Scan(&holder)
		if errors.Is(err, pgx.ErrNoRows) {
			busy = true
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT item, sum(amount)::int FROM `+claimTable+`
			WHERE world = $1 AND chest_id = $2 AND unit_id <> $3 AND NOT (unit_id = ANY($4)) AND renewed_at > $5
			GROUP BY item`, v.World, v.Chest.ID(), v.Unit, gone, live(now))
		if err != nil {
			return err
		}
		floor = map[string]int{}
		var (
			item string
			n    int
		)
		_, err = pgx.ForEachRow(rows, []any{&item, &n}, func() error {
			floor[item] = n
			return nil
		})
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return floor, busy, nil
}

func (p *PostgresClaims) End(ctx context.Context, v chestclaim.Visit, now time.Time, d chestclaim.Delta) error {
	chest := v.Chest.ID()
	keep := chestclaim.Clean(d.Keep)
	return p.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for item, n := range chestclaim.Clean(d.Stored) {
			if keep[item] == 0 {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO `+claimTable+` AS c (world, chest_id, item, unit_id, amount, renewed_at)
				VALUES ($1, $2, $3, $4, LEAST($5::int, $6::int), $7)
				ON CONFLICT (world, chest_id, item, unit_id) DO UPDATE SET
					amount = LEAST($5::int, CASE WHEN c.renewed_at > $8 THEN c.amount ELSE 0 END + $6::int),
					renewed_at = EXCLUDED.renewed_at`,
				v.World, chest, item, v.Unit, keep[item], n, now, live(now)); err != nil {
				return err
			}
		}
		for item, n := range chestclaim.Clean(d.Taken) {
			if _, err := tx.Exec(ctx, `UPDATE `+claimTable+` SET amount = GREATEST(amount - $5::int, 0), renewed_at = $6
				WHERE world = $1 AND chest_id = $2 AND item = $3 AND unit_id = $4 AND renewed_at > $7`,
				v.World, chest, item, v.Unit, n, now, live(now)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+claimTable+`
			WHERE world = $1 AND chest_id = $2 AND unit_id = $3 AND amount = 0`, v.World, chest, v.Unit); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM `+leaseTable+` WHERE world = $1 AND chest_id = $2 AND unit_id = $3`,
			v.World, chest, v.Unit)
		return err
	})
}

func (p *PostgresClaims) Renew(ctx context.Context, world, unit string, now time.Time) error {
	return p.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE `+claimTable+` SET renewed_at = $3
			WHERE world = $1 AND unit_id = $2 AND renewed_at > $4`, world, unit, now, live(now))
		return err
	})
}

func (p *PostgresClaims) Release(ctx context.Context, world, unit string) error {
	return p.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM `+claimTable+` WHERE world = $1 AND unit_id = $2`, world, unit); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM `+leaseTable+` WHERE world = $1 AND unit_id = $2`, world, unit)
		return err
	})
}

func (p *PostgresClaims) Sweep(ctx context.Context, now time.Time) error {
	return p.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM `+claimTable+` WHERE renewed_at <= $1`, live(now)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM `+leaseTable+` WHERE expires_at <= $1`, now)
		return err
	})
}
