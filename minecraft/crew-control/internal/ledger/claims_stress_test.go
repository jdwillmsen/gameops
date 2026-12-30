package ledger

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// Every kind of claim transaction at once, on the same few rows.
func TestPostgresClaimTransactionsDoNotDeadlock(t *testing.T) {
	pool := claimPool(t)
	if _, err := pool.Exec(ctx, `TRUNCATE minecraft.crew_stock_claim, minecraft.crew_chest_lease, minecraft.crew_claim_watch`); err != nil {
		t.Fatal(err)
	}
	deadlocks := func() (n int64) {
		// The counter is written a little after the transactions end.
		time.Sleep(2 * time.Second)
		if err := pool.QueryRow(ctx, `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	store := NewPostgresClaims(pool)
	units := []string{"crew-01", "crew-02", "crew-03", "crew-04", "crew-05", "crew-06"}
	keep := map[string]int{}
	for i := range 12 {
		keep[fmt.Sprintf("item_%d", i)] = 64
	}
	stop, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := map[string]int{}
	work := func(f func(n int) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; stop.Err() == nil; n++ {
				if err := f(n); err != nil {
					mu.Lock()
					failed[err.Error()]++
					mu.Unlock()
				}
			}
		}()
	}
	for i, unit := range units {
		work(func(n int) error {
			v := chestclaim.Visit{World: "crew-lab", Chest: chestclaim.Pos{X: (n + i) % 4}, Unit: unit}
			g, err := store.Begin(ctx, v, time.Now(), nil)
			if err != nil || g.Busy {
				return err
			}
			return store.End(ctx, v, time.Now(), nil, chestclaim.Report{Visit: g.Visit, Found: keep, Stored: keep, Keep: keep})
		})
		work(func(int) error { return store.Declare(ctx, "crew-lab", unit, time.Now(), keep) })
	}
	work(func(n int) error {
		return store.Tend(ctx, "crew-lab", time.Now(), units, []string{units[n%len(units)]})
	})
	// Time moving on in jumps has every claim moved on, as after an outage.
	work(func(n int) error {
		return store.Tend(ctx, "crew-lab", time.Now().Add(time.Duration(n)*3*time.Minute), units, nil)
	})
	wg.Wait()
	if n := deadlocks() - before; n != 0 || len(failed) != 0 {
		t.Fatalf("%d deadlocks, errors %v", n, failed)
	}
}
