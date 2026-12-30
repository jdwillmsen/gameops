package ledger

import (
	"context"
	"errors"
	"slices"
	"sync"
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
	watchTable = "minecraft.crew_claim_watch"

	undefinedTable = "42P01"
	deadlocked     = "40P01"
	// Every claim transaction waits its turn on one row, so a session that
	// died holding it would otherwise have each request wait out its whole
	// timeout on a pooled connection, leaving none for anything else. These
	// last only for the transaction.
	bounds = `SELECT set_config('lock_timeout', '1s', true),
		set_config('idle_in_transaction_session_timeout', '2s', true)`
	// Tries of a transaction the database picked to break a deadlock.
	deadlockTries = 3
)

// PostgresClaims keeps protected stock in the shared database. The migration
// for its tables ships apart from this service, so every call first finds out
// whether they are there and answers chestclaim.ErrOff when they are not.
type PostgresClaims struct {
	db      *Postgres
	present atomic.Bool
	// started holds the worlds this process has resumed watching.
	started sync.Map
}

var _ chestclaim.Store = (*PostgresClaims)(nil)

func NewPostgresClaims(pool *pgxpool.Pool) *PostgresClaims {
	return &PostgresClaims{db: NewPostgres(pool)}
}

// inTx runs fn once the tables are known to exist, holding the world's watch
// row, with the time nobody was watching forgiven. Only the catalog saying so
// makes the tables absent: a failure to ask is an error like any other, since
// claims that cannot be read may still exist.
func (p *PostgresClaims) inTx(ctx context.Context, world string, now time.Time, fn func(context.Context, pgx.Tx) error) error {
	var (
		err error
		pg  *pgconn.PgError
	)
	_, started := p.started.Load(world)
	for range deadlockTries {
		err = p.db.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, bounds); err != nil {
				return err
			}
			if !p.present.Load() {
				var there bool
				if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL AND to_regclass($2) IS NOT NULL
					AND to_regclass($3) IS NOT NULL`, claimTable, leaseTable, watchTable).Scan(&there); err != nil {
					return err
				}
				if !there {
					return chestclaim.ErrOff
				}
				p.present.Store(true)
			}
			if err := resume(ctx, tx, world, now, !started); err != nil {
				return err
			}
			return fn(ctx, tx)
		})
		if !errors.As(err, &pg) || pg.Code != deadlocked {
			break
		}
	}
	if errors.As(err, &pg) && pg.Code == undefinedTable {
		// Asked again next time, when the catalog decides.
		p.present.Store(false)
	}
	if err == nil {
		p.started.Store(world, true)
	}
	return err
}

// resume locks the world's watch row and moves claims on by the time nobody was
// watching. The first call of a process counts as such a time however short, so
// that units are given a while to be seen.
//
// Every claim transaction takes this row before any other and keeps it, so the
// claim and lease rows of a world are only ever held by one of them: they can
// be updated in any order without two transactions waiting on each other.
func resume(ctx context.Context, tx pgx.Tx, world string, now time.Time, first bool) error {
	if _, err := tx.Exec(ctx, `INSERT INTO `+watchTable+` (world, ticked_at) VALUES ($1, $2)
		ON CONFLICT (world) DO NOTHING`, world, now); err != nil {
		return err
	}
	var watched time.Time
	if err := tx.QueryRow(ctx, `SELECT ticked_at FROM `+watchTable+` WHERE world = $1 FOR UPDATE`,
		world).Scan(&watched); err != nil {
		return err
	}
	gap := now.Sub(watched)
	if gap <= 0 || !first && gap <= chestclaim.MaxGap {
		return nil
	}
	// The same sum as chestclaim.Resumed, over every claim live at watched.
	if _, err := tx.Exec(ctx, `UPDATE `+claimTable+`
		SET renewed_at = LEAST($2::timestamptz, GREATEST(renewed_at + $3::bigint * interval '1 microsecond', $4::timestamptz))
		WHERE world = $1 AND renewed_at > $5`,
		world, now, gap.Microseconds(), live(now).Add(chestclaim.Grace), live(watched)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE `+watchTable+` SET ticked_at = $2 WHERE world = $1`, world, now)
	return err
}

// live is the latest renewal that no longer counts at now.
func live(now time.Time) time.Time { return now.Add(-chestclaim.MaxUnseen - chestclaim.Slack) }

func holdings(ctx context.Context, tx pgx.Tx, v chestclaim.Visit, now time.Time) (chestclaim.Holdings, error) {
	rows, err := tx.Query(ctx, `SELECT unit_id, item, amount FROM `+claimTable+`
		WHERE world = $1 AND chest_id = $2 AND renewed_at > $3`, v.World, v.Chest.ID(), live(now))
	if err != nil {
		return nil, err
	}
	h := chestclaim.Holdings{}
	var (
		unit, item string
		n          int
	)
	_, err = pgx.ForEachRow(rows, []any{&unit, &item, &n}, func() error {
		if h[unit] == nil {
			h[unit] = map[string]int{}
		}
		h[unit][item] = n
		return nil
	})
	return h, err
}

func (p *PostgresClaims) Begin(ctx context.Context, v chestclaim.Visit, now time.Time, gone []string) (chestclaim.Grant, error) {
	var g chestclaim.Grant
	err := p.inTx(ctx, v.World, now, func(ctx context.Context, tx pgx.Tx) error {
		// The conflicting row is what serialises two units: the second waits
		// for the first to commit and then finds the chest leased.
		id := chestclaim.NewVisitID()
		err := tx.QueryRow(ctx, `INSERT INTO `+leaseTable+` AS l (world, chest_id, unit_id, visit_id, expires_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (world, chest_id) DO UPDATE SET unit_id = EXCLUDED.unit_id, visit_id = EXCLUDED.visit_id,
				expires_at = EXCLUDED.expires_at
			WHERE l.unit_id = EXCLUDED.unit_id OR l.expires_at <= $6
			RETURNING visit_id`,
			v.World, v.Chest.ID(), v.Unit, id, now.Add(chestclaim.LeaseTTL), now).Scan(&g.Visit)
		if errors.Is(err, pgx.ErrNoRows) {
			g.Busy = true
			return nil
		}
		if err != nil {
			return err
		}
		h, err := holdings(ctx, tx, v, now)
		if err != nil {
			return err
		}
		g.Floor = map[string]int{}
		for unit, items := range h {
			if unit == v.Unit || slices.Contains(gone, unit) {
				continue
			}
			for item, n := range items {
				g.Floor[item] += n
			}
		}
		return nil
	})
	if err != nil {
		return chestclaim.Grant{}, err
	}
	return g, nil
}

func (p *PostgresClaims) End(ctx context.Context, v chestclaim.Visit, now time.Time, gone []string, r chestclaim.Report) error {
	chest := v.Chest.ID()
	var full bool
	err := p.inTx(ctx, v.World, now, func(ctx context.Context, tx pgx.Tx) error {
		// Giving the lease up is what makes a report count once, and it
		// commits or not together with what the report changes.
		tag, err := tx.Exec(ctx, `DELETE FROM `+leaseTable+`
			WHERE world = $1 AND chest_id = $2 AND unit_id = $3 AND visit_id = $4 AND expires_at > $5`,
			v.World, chest, v.Unit, r.Visit, now)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		h, err := holdings(ctx, tx, v, now)
		if err != nil {
			return err
		}
		had := map[string]map[string]bool{}
		for unit, items := range h {
			had[unit] = map[string]bool{}
			for item := range items {
				had[unit][item] = true
			}
		}
		h.Settle(v.Unit, gone, r)
		full = false
		for unit, items := range h {
			for item, n := range items {
				switch {
				case n <= 0:
					_, err = tx.Exec(ctx, `DELETE FROM `+claimTable+`
						WHERE world = $1 AND chest_id = $2 AND item = $3 AND unit_id = $4`, v.World, chest, item, unit)
				case had[unit][item]:
					_, err = tx.Exec(ctx, `UPDATE `+claimTable+` SET amount = $5,
						renewed_at = CASE WHEN $6 THEN $7::timestamptz ELSE renewed_at END
						WHERE world = $1 AND chest_id = $2 AND item = $3 AND unit_id = $4`,
						v.World, chest, item, unit, n, unit == v.Unit, now)
				default:
					var tag pgconn.CommandTag
					// An expired row not yet swept is taken over; otherwise
					// a unit at its bound gets no new one.
					tag, err = tx.Exec(ctx, `INSERT INTO `+claimTable+` (world, chest_id, item, unit_id, amount, renewed_at)
						SELECT $1, $2, $3, $4, $5::int, $6::timestamptz
						WHERE (SELECT count(*) FROM `+claimTable+` WHERE world = $1 AND unit_id = $4) < $7
							OR EXISTS (SELECT 1 FROM `+claimTable+` WHERE world = $1 AND chest_id = $2 AND item = $3 AND unit_id = $4)
						ON CONFLICT (world, chest_id, item, unit_id) DO UPDATE SET amount = EXCLUDED.amount,
							renewed_at = EXCLUDED.renewed_at`,
						v.World, chest, item, unit, n, now, chestclaim.MaxUnitClaims)
					full = full || err == nil && tag.RowsAffected() == 0
				}
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil && full {
		return chestclaim.ErrFull
	}
	return err
}

func (p *PostgresClaims) Declare(ctx context.Context, world, unit string, now time.Time, keep map[string]int) error {
	items := []string{}
	counts := []int32{}
	for item, n := range chestclaim.Clean(keep) {
		items = append(items, item)
		counts = append(counts, int32(n))
	}
	return p.inTx(ctx, world, now, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM `+claimTable+`
			WHERE world = $1 AND unit_id = $2 AND NOT (item = ANY($3))`, world, unit, items); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE `+claimTable+` AS c SET amount = k.n
			FROM unnest($3::text[], $4::int[]) AS k(item, n)
			WHERE c.world = $1 AND c.unit_id = $2 AND c.item = k.item AND c.amount > k.n`,
			world, unit, items, counts)
		return err
	})
}

func (p *PostgresClaims) Tend(ctx context.Context, world string, now time.Time, seen, released []string) error {
	if seen == nil {
		seen = []string{}
	}
	if released == nil {
		released = []string{}
	}
	return p.inTx(ctx, world, now, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			// Leases before claims, the order a visit takes them in.
			{`DELETE FROM ` + leaseTable + ` WHERE world = $1 AND (unit_id = ANY($2) OR expires_at <= $3)`,
				[]any{world, released, now}},
			{`DELETE FROM ` + claimTable + ` WHERE world = $1 AND (unit_id = ANY($2) OR renewed_at <= $3)`,
				[]any{world, released, live(now)}},
			{`UPDATE ` + claimTable + ` SET renewed_at = $3 WHERE world = $1 AND unit_id = ANY($2)`,
				[]any{world, seen, now}},
			{`INSERT INTO ` + watchTable + ` (world, ticked_at) VALUES ($1, $2)
				ON CONFLICT (world) DO UPDATE SET ticked_at = EXCLUDED.ticked_at`, []any{world, now}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
}
