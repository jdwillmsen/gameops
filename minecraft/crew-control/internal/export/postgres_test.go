package export

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRecordWritesAnAuditRow(t *testing.T) {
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
	sql, err := os.ReadFile("../../migrations/V16__minecraft_crew_export_audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`CREATE SCHEMA IF NOT EXISTS minecraft`, string(sql), `TRUNCATE ` + auditTable} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	for _, a := range []Audit{
		{Operator: "owner", WindowID: "w1", Unit: "crew-01", From: at, To: at, Lines: 3, At: at},
		{Operator: "owner", WindowID: "w2", Job: "6f1b0a52-6f0e-4a1b-9d2f-0c3a4f9d1e11", From: at, To: at, At: at},
	} {
		if err := Record(ctx, pool, a); err != nil {
			t.Fatal(err)
		}
	}
	var units, jobs int
	if err := pool.QueryRow(ctx, `SELECT count(unit), count(job_id) FROM `+auditTable).Scan(&units, &jobs); err != nil {
		t.Fatal(err)
	}
	if units != 1 || jobs != 1 {
		t.Fatalf("units %d jobs %d, want one of each", units, jobs)
	}
}
