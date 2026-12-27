package worldcol

import (
	"context"
	"os"
	"testing"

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
	if _, err := pool.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS minecraft`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"crew_work", "crew_event", "crew_position", "crew_alert", "crew_job", "crew_place", "crew_stock"} {
		if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS minecraft.`+table); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `CREATE TABLE minecraft.`+table+` (id integer)`); err != nil {
			t.Fatal(err)
		}
	}

	oldEvery := every
	every = 0
	t.Cleanup(func() { every = oldEvery })
	probe := &Probe{pool: pool}
	found := 0
	probe.Configure(nil, func() { found++ })
	if probe.Present(ctx) {
		t.Fatal("columns unexpectedly present in the old schema")
	}
	for _, table := range []string{"crew_work", "crew_event", "crew_position", "crew_alert", "crew_job", "crew_place"} {
		if _, err := pool.Exec(ctx, `ALTER TABLE minecraft.`+table+` ADD COLUMN world text NOT NULL DEFAULT 'crew-lab'`); err != nil {
			t.Fatal(err)
		}
	}
	if probe.Present(ctx) {
		t.Fatal("partial migration was reported present")
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE minecraft.crew_stock ADD COLUMN world text NOT NULL DEFAULT 'crew-lab'`); err != nil {
		t.Fatal(err)
	}
	present := probe.Present(ctx)
	if !present || !probe.Present(ctx) || found != 1 {
		t.Fatalf("present=%v callback count=%d, want true and one callback", present, found)
	}
}
