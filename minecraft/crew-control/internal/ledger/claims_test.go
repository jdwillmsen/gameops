package ledger

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

func TestMemoryClaims(t *testing.T) {
	claimSuite(t, func(t *testing.T) chestclaim.Store { return chestclaim.NewMemory() })
}

func claimPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestPostgresClaims(t *testing.T) {
	pool := claimPool(t)
	claimSuite(t, func(t *testing.T) chestclaim.Store {
		if _, err := pool.Exec(ctx, `TRUNCATE minecraft.crew_stock_claim, minecraft.crew_chest_lease`); err != nil {
			t.Fatal(err)
		}
		return NewPostgresClaims(pool)
	})
}

func TestPostgresClaimsAreOffUntilTheTablesExist(t *testing.T) {
	pool := claimPool(t)
	migration, err := os.ReadFile("../../migrations/V20__minecraft_crew_stock_claims.sql")
	if err != nil {
		t.Fatal(err)
	}
	restore := func() {
		if _, err := pool.Exec(ctx, string(migration)); err != nil {
			t.Fatalf("V20: %v", err)
		}
	}
	t.Cleanup(restore)
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS minecraft.crew_stock_claim, minecraft.crew_chest_lease`); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresClaims(pool)
	v := chestclaim.Visit{World: "crew-lab", Chest: chestclaim.Pos{X: 1, Y: 64, Z: 1}, Unit: "crew-01"}
	now := time.Now()
	for name, err := range map[string]error{
		"begin": func() error { _, _, err := store.Begin(ctx, v, now, nil); return err }(),
		"end":   store.End(ctx, v, now, chestclaim.Delta{}),
		"renew": store.Renew(ctx, v.World, v.Unit, now),
		"free":  store.Release(ctx, v.World, v.Unit),
		"sweep": store.Sweep(ctx, now),
	} {
		if !errors.Is(err, chestclaim.ErrOff) {
			t.Errorf("%s before the migration = %v, want ErrOff", name, err)
		}
	}
	restore()
	if _, _, err := store.Begin(ctx, v, now, nil); err != nil {
		t.Fatalf("begin after the migration: %v", err)
	}
}

func TestPostgresClaimsUnreachableIsNotOff(t *testing.T) {
	pool := claimPool(t)
	closed, err := pgxpool.New(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	_, _, err = NewPostgresClaims(closed).Begin(ctx, chestclaim.Visit{World: "crew-lab", Unit: "crew-01"}, time.Now(), nil)
	if err == nil || errors.Is(err, chestclaim.ErrOff) {
		t.Fatalf("err = %v, want an error that is not ErrOff", err)
	}
}

func claimSuite(t *testing.T, mk func(*testing.T) chestclaim.Store) {
	pos := chestclaim.Pos{X: -3, Y: 64, Z: 7}
	at := func(unit string) chestclaim.Visit {
		return chestclaim.Visit{World: "crew-lab", Chest: pos, Unit: unit}
	}
	t0 := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	stored := func(n, keep int) chestclaim.Delta {
		return chestclaim.Delta{Stored: map[string]int{"coal": n}, Keep: map[string]int{"coal": keep}}
	}
	// floorFor is what unit must leave, taking the lease and giving it back.
	floorFor := func(t *testing.T, s chestclaim.Store, v chestclaim.Visit, now time.Time, gone ...string) int {
		t.Helper()
		floor, busy, err := s.Begin(ctx, v, now, gone)
		must(t, err)
		if busy {
			t.Fatal("chest busy")
		}
		must(t, s.End(ctx, v, now, chestclaim.Delta{}))
		return floor["coal"]
	}
	claim := func(t *testing.T, s chestclaim.Store, unit string, now time.Time, n, keep int) {
		t.Helper()
		must(t, s.End(ctx, at(unit), now, stored(n, keep)))
	}
	want := func(t *testing.T, got, want int) {
		t.Helper()
		if got != want {
			t.Fatalf("floor = %d, want %d", got, want)
		}
	}
	cases := map[string]func(*testing.T, chestclaim.Store){
		"others leave a claim, its owner does not": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			want(t, floorFor(t, s, at("crew-02"), t0), 10)
			want(t, floorFor(t, s, at("crew-01"), t0), 0)
		},
		"claims add up and stop at what the unit keeps": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			claim(t, s, "crew-01", t0, 10, 16)
			claim(t, s, "crew-02", t0, 3, 16)
			want(t, floorFor(t, s, at("crew-03"), t0), 19)
		},
		"nothing is claimed of an item not kept": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 0)
			want(t, floorFor(t, s, at("crew-02"), t0), 0)
		},
		"taking spends the claim": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			must(t, s.End(ctx, at("crew-01"), t0, chestclaim.Delta{Taken: map[string]int{"coal": 4}}))
			want(t, floorFor(t, s, at("crew-02"), t0), 6)
			must(t, s.End(ctx, at("crew-01"), t0, chestclaim.Delta{Taken: map[string]int{"coal": 40}}))
			want(t, floorFor(t, s, at("crew-02"), t0), 0)
		},
		"another world and another chest are apart": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			other := at("crew-02")
			other.World = "fwb"
			want(t, floorFor(t, s, other, t0), 0)
			other = at("crew-02")
			other.Chest.X++
			want(t, floorFor(t, s, other, t0), 0)
		},
		"one unit at a time has the chest": func(t *testing.T, s chestclaim.Store) {
			_, busy, err := s.Begin(ctx, at("crew-01"), t0, nil)
			must(t, err)
			if busy {
				t.Fatal("first visit busy")
			}
			if _, busy, err = s.Begin(ctx, at("crew-02"), t0.Add(chestclaim.LeaseTTL-time.Second), nil); err != nil || !busy {
				t.Fatalf("second unit busy=%v err=%v, want busy", busy, err)
			}
			if _, busy, err = s.Begin(ctx, at("crew-01"), t0, nil); err != nil || busy {
				t.Fatalf("holder asking again busy=%v err=%v", busy, err)
			}
			// Another unit's report must not free the holder's lease.
			must(t, s.End(ctx, at("crew-02"), t0, chestclaim.Delta{}))
			if _, busy, err = s.Begin(ctx, at("crew-02"), t0, nil); err != nil || !busy {
				t.Fatalf("after a stranger's end busy=%v err=%v, want busy", busy, err)
			}
			must(t, s.End(ctx, at("crew-01"), t0, chestclaim.Delta{}))
			if _, busy, err = s.Begin(ctx, at("crew-02"), t0, nil); err != nil || busy {
				t.Fatalf("after the holder's end busy=%v err=%v", busy, err)
			}
		},
		"a lease lapses": func(t *testing.T, s chestclaim.Store) {
			_, _, err := s.Begin(ctx, at("crew-01"), t0, nil)
			must(t, err)
			if _, busy, err := s.Begin(ctx, at("crew-02"), t0.Add(chestclaim.LeaseTTL), nil); err != nil || busy {
				t.Fatalf("busy=%v err=%v after the ttl", busy, err)
			}
		},
		"of units asking at once one wins": func(t *testing.T, s chestclaim.Store) {
			var wg sync.WaitGroup
			var mu sync.Mutex
			won := 0
			for _, unit := range []string{"crew-01", "crew-02", "crew-03", "crew-04", "crew-05", "crew-06"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, busy, err := s.Begin(ctx, at(unit), t0, nil)
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						t.Error(err)
					} else if !busy {
						won++
					}
				}()
			}
			wg.Wait()
			if won != 1 {
				t.Fatalf("%d units got the chest", won)
			}
		},
		"a unit seen within a day keeps its claim": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			now := t0.Add(chestclaim.MaxUnseen - time.Second)
			want(t, floorFor(t, s, at("crew-02"), now), 10)
			must(t, s.Sweep(ctx, now))
			want(t, floorFor(t, s, at("crew-02"), now), 10)
		},
		"a unit unseen for a day loses it": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			want(t, floorFor(t, s, at("crew-02"), t0.Add(chestclaim.MaxUnseen)), 0)
		},
		"being seen renews a claim but does not revive one": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			seen := t0.Add(20 * time.Hour)
			must(t, s.Renew(ctx, "crew-lab", "crew-01", seen))
			want(t, floorFor(t, s, at("crew-02"), seen.Add(23*time.Hour)), 10)
			late := seen.Add(chestclaim.MaxUnseen)
			must(t, s.Renew(ctx, "crew-lab", "crew-01", late))
			want(t, floorFor(t, s, at("crew-02"), late), 0)
			// A deposit after expiry starts from nothing.
			claim(t, s, "crew-01", late, 2, 16)
			want(t, floorFor(t, s, at("crew-02"), late), 2)
		},
		"a retired unit's claim is gone": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			want(t, floorFor(t, s, at("crew-02"), t0, "crew-01"), 0)
			_, _, err := s.Begin(ctx, at("crew-01"), t0, nil)
			must(t, err)
			must(t, s.Release(ctx, "crew-lab", "crew-01"))
			want(t, floorFor(t, s, at("crew-02"), t0), 0)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) { run(t, mk(t)) })
	}
}
