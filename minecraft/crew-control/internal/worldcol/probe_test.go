package worldcol

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProbeRechecksUntilAllWorldColumnsExist(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, table := range []string{"crew_work", "crew_event", "crew_position", "crew_alert", "crew_job", "crew_place", "crew_stock"} {
		if _, err := pool.Exec(ctx, `ALTER TABLE minecraft.`+table+` DROP COLUMN IF EXISTS world`); err != nil {
			t.Fatal(err)
		}
	}

	oldEvery := every
	every = 0
	t.Cleanup(func() { every = oldEvery })
	probe := &Probe{pool: pool}
	found := 0
	probe.Configure(nil, func() { found++ })
	present, err := probe.Present(ctx)
	if err != nil || present {
		t.Fatalf("old schema: present=%v err=%v, want false", present, err)
	}
	for _, table := range []string{"crew_work", "crew_event", "crew_position", "crew_alert", "crew_job", "crew_place"} {
		if _, err := pool.Exec(ctx, `ALTER TABLE minecraft.`+table+` ADD COLUMN world text NOT NULL DEFAULT 'crew-lab'`); err != nil {
			t.Fatal(err)
		}
	}
	present, err = probe.Present(ctx)
	if err != nil || present {
		t.Fatalf("partial migration: present=%v err=%v, want false", present, err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE minecraft.crew_stock ADD COLUMN world text NOT NULL DEFAULT 'crew-lab'`); err != nil {
		t.Fatal(err)
	}
	present, err = probe.Present(ctx)
	if err != nil || !present {
		t.Fatalf("present=%v err=%v, want true", present, err)
	}
	present, err = probe.Present(ctx)
	if err != nil || !present || found != 1 {
		t.Fatalf("present=%v err=%v callback count=%d, want true and one callback", present, err, found)
	}
}

func TestFailedProbeIsNotCachedAsAMissingWorldColumn(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	oldEvery := every
	every = time.Minute
	t.Cleanup(func() { every = oldEvery })

	probe := &Probe{pool: pool}
	dead, cancel := context.WithCancel(ctx)
	cancel()
	present, err := probe.Present(dead)
	if err == nil || present {
		t.Fatalf("cancelled probe: present=%v err=%v, want an error", present, err)
	}
	present, err = probe.Present(ctx)
	if err != nil || !present {
		t.Fatalf("after a failed probe: present=%v err=%v, want true", present, err)
	}
}

func TestFailedProbeRetriesSoonerThanAMissingColumn(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	held, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			held.Release()
			released = true
		}
	}

	oldTimeout, oldRetry, oldEvery := timeout, retry, every
	timeout = 200 * time.Millisecond
	retry = time.Hour
	every = time.Minute
	t.Cleanup(func() {
		timeout, retry, every = oldTimeout, oldRetry, oldEvery
		release()
	})

	probe := &Probe{pool: pool}
	present, err := probe.Present(ctx)
	if err == nil || present {
		t.Fatalf("blocked probe: present=%v err=%v, want an error", present, err)
	}
	release()

	start := time.Now()
	present, err = probe.Present(ctx)
	if err == nil || present {
		t.Fatalf("cached failure: present=%v err=%v, want the probe error", present, err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("a failed probe was retried on the next call")
	}

	retry = 0
	present, err = probe.Present(ctx)
	if err != nil || !present {
		t.Fatalf("after the retry window: present=%v err=%v, want true", present, err)
	}
}
