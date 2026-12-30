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
		if _, err := pool.Exec(ctx, `TRUNCATE minecraft.crew_stock_claim, minecraft.crew_chest_lease, minecraft.crew_claim_watch`); err != nil {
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
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS minecraft.crew_stock_claim, minecraft.crew_chest_lease, minecraft.crew_claim_watch`); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresClaims(pool)
	v := chestclaim.Visit{World: "crew-lab", Chest: chestclaim.Pos{X: 1, Y: 64, Z: 1}, Unit: "crew-01"}
	now := time.Now()
	for name, err := range map[string]error{
		"begin":   func() error { _, err := store.Begin(ctx, v, now, nil); return err }(),
		"end":     store.End(ctx, v, now, nil, chestclaim.Report{}),
		"declare": store.Declare(ctx, v.World, v.Unit, now, nil),
		"tend":    store.Tend(ctx, v.World, now, nil, nil),
	} {
		if !errors.Is(err, chestclaim.ErrOff) {
			t.Errorf("%s before the migration = %v, want ErrOff", name, err)
		}
	}
	restore()
	if _, err := store.Begin(ctx, v, now, nil); err != nil {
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
	_, err = NewPostgresClaims(closed).Begin(ctx, chestclaim.Visit{World: "crew-lab", Unit: "crew-01"}, time.Now(), nil)
	if err == nil || errors.Is(err, chestclaim.ErrOff) {
		t.Fatalf("err = %v, want an error that is not ErrOff", err)
	}
}

// A claim made in one process is reported once, however many processes the
// report reaches.
func TestPostgresClaimsSurviveARestart(t *testing.T) {
	pool := claimPool(t)
	if _, err := pool.Exec(ctx, `TRUNCATE minecraft.crew_stock_claim, minecraft.crew_chest_lease, minecraft.crew_claim_watch`); err != nil {
		t.Fatal(err)
	}
	v := chestclaim.Visit{World: "crew-lab", Chest: chestclaim.Pos{X: 1, Y: 64, Z: 1}, Unit: "crew-01"}
	now := time.Now()
	before := NewPostgresClaims(pool)
	g, err := before.Begin(ctx, v, now, nil)
	must(t, err)
	report := chestclaim.Report{Visit: g.Visit, Stored: map[string]int{"coal": 6}, Keep: map[string]int{"coal": 16}}
	after := NewPostgresClaims(pool)
	must(t, after.End(ctx, v, now, nil, report))
	must(t, NewPostgresClaims(pool).End(ctx, v, now, nil, report))
	v.Unit = "crew-02"
	g, err = after.Begin(ctx, v, now, nil)
	must(t, err)
	if g.Floor["coal"] != 6 {
		t.Fatalf("floor = %v, want 6 coal", g.Floor)
	}
}

func claimSuite(t *testing.T, mk func(*testing.T) chestclaim.Store) {
	pos := chestclaim.Pos{X: -3, Y: 64, Z: 7}
	at := func(unit string) chestclaim.Visit {
		return chestclaim.Visit{World: "crew-lab", Chest: pos, Unit: unit}
	}
	t0 := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	coal := func(n int) map[string]int { return map[string]int{"coal": n} }
	begin := func(t *testing.T, s chestclaim.Store, v chestclaim.Visit, now time.Time, gone ...string) chestclaim.Grant {
		t.Helper()
		g, err := s.Begin(ctx, v, now, gone)
		must(t, err)
		return g
	}
	// visit is a whole turn at v, reporting r.
	visit := func(t *testing.T, s chestclaim.Store, v chestclaim.Visit, now time.Time, r chestclaim.Report) int {
		t.Helper()
		g := begin(t, s, v, now)
		if g.Busy {
			t.Fatal("chest busy")
		}
		r.Visit = g.Visit
		must(t, s.End(ctx, v, now, nil, r))
		return g.Floor["coal"]
	}
	claim := func(t *testing.T, s chestclaim.Store, unit string, now time.Time, n, keep int) {
		t.Helper()
		visit(t, s, at(unit), now, chestclaim.Report{Stored: coal(n), Keep: coal(keep)})
	}
	// floorFor is what v must leave, saying nothing about the chest.
	floorFor := func(t *testing.T, s chestclaim.Store, v chestclaim.Visit, now time.Time, gone ...string) int {
		t.Helper()
		g := begin(t, s, v, now, gone...)
		must(t, s.End(ctx, v, now, gone, chestclaim.Report{Visit: g.Visit}))
		return g.Floor["coal"]
	}
	// watch tends the world from one time to another, seeing the units named.
	watch := func(t *testing.T, s chestclaim.Store, from, to time.Time, seen ...string) {
		t.Helper()
		for now := from; now.Before(to); now = now.Add(chestclaim.MaxGap) {
			must(t, s.Tend(ctx, "crew-lab", now, seen, nil))
		}
		must(t, s.Tend(ctx, "crew-lab", to, seen, nil))
	}
	want := func(t *testing.T, got, want int) {
		t.Helper()
		if got != want {
			t.Fatalf("floor = %d, want %d", got, want)
		}
	}
	const day = chestclaim.MaxUnseen + chestclaim.Slack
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
		"free stock is taken before a unit's own claim": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			take := func(found, n int) {
				visit(t, s, at("crew-01"), t0, chestclaim.Report{Found: coal(found), Taken: coal(n), Keep: coal(16)})
			}
			take(64, 16)
			want(t, floorFor(t, s, at("crew-02"), t0), 16)
			take(48, 40)
			want(t, floorFor(t, s, at("crew-02"), t0), 8)
		},
		"a take spends only the taker's claim": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			claim(t, s, "crew-02", t0, 16, 16)
			visit(t, s, at("crew-01"), t0, chestclaim.Report{Found: coal(32), Taken: coal(10), Keep: coal(16)})
			want(t, floorFor(t, s, at("crew-02"), t0), 6)
			want(t, floorFor(t, s, at("crew-01"), t0), 16)
		},
		"a loss is shared in proportion, rounded down": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			claim(t, s, "crew-02", t0, 7, 16)
			visit(t, s, at("crew-03"), t0, chestclaim.Report{Found: coal(10)})
			want(t, floorFor(t, s, at("crew-02"), t0), 6)
			want(t, floorFor(t, s, at("crew-01"), t0), 3)
		},
		"an empty chest ends every claim": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			visit(t, s, at("crew-02"), t0, chestclaim.Report{Found: map[string]int{}})
			want(t, floorFor(t, s, at("crew-03"), t0), 0)
		},
		"a chest not read shrinks nothing": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			visit(t, s, at("crew-02"), t0, chestclaim.Report{Taken: coal(16)})
			want(t, floorFor(t, s, at("crew-03"), t0), 16)
		},
		"keeping less gives up the difference everywhere": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 16, 16)
			other := at("crew-01")
			other.Chest.X++
			visit(t, s, other, t0, chestclaim.Report{Stored: coal(9), Keep: coal(16)})
			must(t, s.Declare(ctx, "crew-lab", "crew-01", t0, coal(4)))
			want(t, floorFor(t, s, at("crew-02"), t0), 4)
			other.Unit = "crew-02"
			want(t, floorFor(t, s, other, t0), 4)
			must(t, s.Declare(ctx, "crew-lab", "crew-01", t0, nil))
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
		"a report counts once": func(t *testing.T, s chestclaim.Store) {
			g := begin(t, s, at("crew-01"), t0)
			r := chestclaim.Report{Visit: g.Visit, Stored: coal(6), Keep: coal(16)}
			must(t, s.End(ctx, at("crew-01"), t0, nil, r))
			must(t, s.End(ctx, at("crew-01"), t0, nil, r))
			want(t, floorFor(t, s, at("crew-02"), t0), 6)
		},
		"an old visit's report does not count against a new one": func(t *testing.T, s chestclaim.Store) {
			old := begin(t, s, at("crew-01"), t0)
			fresh := begin(t, s, at("crew-01"), t0)
			must(t, s.End(ctx, at("crew-01"), t0, nil, chestclaim.Report{Visit: old.Visit, Stored: coal(6), Keep: coal(16)}))
			if g := begin(t, s, at("crew-02"), t0); !g.Busy {
				t.Fatal("the old report gave up the new lease")
			}
			must(t, s.End(ctx, at("crew-01"), t0, nil, chestclaim.Report{Visit: fresh.Visit}))
			want(t, floorFor(t, s, at("crew-02"), t0), 0)
		},
		"one unit at a time has the chest": func(t *testing.T, s chestclaim.Store) {
			g := begin(t, s, at("crew-01"), t0)
			if !begin(t, s, at("crew-02"), t0.Add(chestclaim.LeaseTTL-time.Second)).Busy {
				t.Fatal("second unit got the chest")
			}
			// Another unit's report must not free the holder's lease.
			must(t, s.End(ctx, at("crew-02"), t0, nil, chestclaim.Report{Visit: g.Visit}))
			if !begin(t, s, at("crew-02"), t0).Busy {
				t.Fatal("a stranger's report gave the chest up")
			}
			must(t, s.End(ctx, at("crew-01"), t0, nil, chestclaim.Report{Visit: g.Visit}))
			if begin(t, s, at("crew-02"), t0).Busy {
				t.Fatal("still busy after the holder's report")
			}
		},
		"a lease lapses": func(t *testing.T, s chestclaim.Store) {
			begin(t, s, at("crew-01"), t0)
			if begin(t, s, at("crew-02"), t0.Add(chestclaim.LeaseTTL)).Busy {
				t.Fatal("busy after the ttl")
			}
		},
		"of units asking at once one wins": func(t *testing.T, s chestclaim.Store) {
			must(t, s.Tend(ctx, "crew-lab", t0, nil, nil))
			var wg sync.WaitGroup
			var mu sync.Mutex
			won := 0
			for _, unit := range []string{"crew-01", "crew-02", "crew-03", "crew-04", "crew-05", "crew-06"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					g, err := s.Begin(ctx, at(unit), t0, nil)
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						t.Error(err)
					} else if !g.Busy {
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
			watch(t, s, t0, now)
			want(t, floorFor(t, s, at("crew-02"), now), 10)
		},
		"a unit watched for and not seen for a day loses it": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			watch(t, s, t0, t0.Add(day))
			want(t, floorFor(t, s, at("crew-02"), t0.Add(day)), 0)
		},
		"being seen renews a claim but does not revive one": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			seen := t0.Add(20 * time.Hour)
			watch(t, s, t0, seen.Add(-time.Minute))
			watch(t, s, seen, seen, "crew-01")
			watch(t, s, seen, seen.Add(23*time.Hour))
			want(t, floorFor(t, s, at("crew-02"), seen.Add(23*time.Hour)), 10)
			late := seen.Add(day)
			watch(t, s, seen.Add(23*time.Hour), late)
			watch(t, s, late, late, "crew-01")
			want(t, floorFor(t, s, at("crew-02"), late), 0)
			// A deposit after expiry starts from nothing.
			claim(t, s, "crew-01", late, 2, 16)
			want(t, floorFor(t, s, at("crew-02"), late), 2)
		},
		"blind time does not count and leaves a while to be seen": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			nearly := t0.Add(chestclaim.MaxUnseen - time.Minute)
			watch(t, s, t0, nearly)
			back := nearly.Add(48 * time.Hour)
			watch(t, s, back, back.Add(chestclaim.Grace-time.Minute))
			want(t, floorFor(t, s, at("crew-02"), back.Add(chestclaim.Grace-time.Minute)), 10)
			// Still not seen: it ends.
			watch(t, s, back.Add(chestclaim.Grace-time.Minute), back.Add(chestclaim.Grace))
			want(t, floorFor(t, s, at("crew-02"), back.Add(chestclaim.Grace)), 0)
		},
		"a claim already ended is not revived by blind time": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			watch(t, s, t0, t0.Add(day-time.Minute))
			// The last look was before it ended; this one is long after.
			watch(t, s, t0.Add(day), t0.Add(day))
			back := t0.Add(72 * time.Hour)
			want(t, floorFor(t, s, at("crew-02"), back), 0)
		},
		"a released unit's claim is gone": func(t *testing.T, s chestclaim.Store) {
			claim(t, s, "crew-01", t0, 10, 16)
			want(t, floorFor(t, s, at("crew-02"), t0, "crew-01"), 0)
			begin(t, s, at("crew-01"), t0)
			must(t, s.Tend(ctx, "crew-lab", t0, nil, []string{"crew-01"}))
			want(t, floorFor(t, s, at("crew-02"), t0), 0)
		},
		"a unit holds no more than its bound": func(t *testing.T, s chestclaim.Store) {
			v := at("crew-01")
			for x := range chestclaim.MaxUnitClaims + 1 {
				v.Chest.X = x
				g := begin(t, s, v, t0)
				err := s.End(ctx, v, t0, nil, chestclaim.Report{Visit: g.Visit, Stored: coal(1), Keep: coal(1)})
				if full := x >= chestclaim.MaxUnitClaims; full != errors.Is(err, chestclaim.ErrFull) || !full && err != nil {
					t.Fatalf("claim %d: %v", x+1, err)
				}
			}
			other := at("crew-02")
			other.Chest.X = chestclaim.MaxUnitClaims - 1
			want(t, floorFor(t, s, other, t0), 1)
			other.Chest.X++
			want(t, floorFor(t, s, other, t0), 0)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) { run(t, mk(t)) })
	}
}
