package ledger

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// smallPool is the size the service's pool has.
func smallPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg := claimPool(t).Config()
	cfg.MaxConns = 5
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// A session that died holding a world's row must not take the pool with it.
func TestPostgresAHeldWatchRowDoesNotStarveThePool(t *testing.T) {
	holder := claimPool(t)
	pool := smallPool(t)
	store := NewPostgresClaims(pool)
	must(t, store.Tend(ctx, "stuck", time.Now(), nil, nil))
	tx, err := holder.Begin(ctx)
	must(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SELECT 1 FROM minecraft.crew_claim_watch WHERE world = 'stuck' FOR UPDATE`)
	must(t, err)

	var wg sync.WaitGroup
	defer wg.Wait()
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := chestclaim.Visit{World: "stuck", Unit: "crew-01"}
			if _, err := store.Begin(ctx, v, time.Now(), nil); err == nil || errors.Is(err, chestclaim.ErrOff) {
				t.Errorf("begin against a held row = %v, want a failure that is not off", err)
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	soon, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var one int
	must(t, pool.QueryRow(soon, `SELECT 1`).Scan(&one))
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("an unrelated query waited %v", took)
	}
}

// A claim transaction that stops talking is ended by the database, which
// frees what it holds.
func TestPostgresAnIdleClaimTransactionIsEnded(t *testing.T) {
	store := NewPostgresClaims(claimPool(t))
	err := store.inTx(ctx, "idle", time.Now(), func(ctx context.Context, tx pgx.Tx) error {
		time.Sleep(3 * time.Second)
		_, err := tx.Exec(ctx, `SELECT 1`)
		return err
	})
	if err == nil {
		t.Fatal("a transaction idle for three seconds went on")
	}
}
