package events

import (
	"context"
	"errors"
	"testing"
	"time"
)

func unit(name string) []Event {
	return []Event{{Unit: name, At: time.Now(), Kind: "online", Severity: SevOK}}
}

// The table hands out an id when a row is inserted and shows the row when its
// transaction commits, so a slow append could appear behind a faster one that
// started after it, under the id a live reader had already passed.
func TestAppendsBecomeVisibleInIDOrder(t *testing.T) {
	p := pgStore(t)
	for _, stmt := range []string{
		`CREATE OR REPLACE FUNCTION minecraft.test_slow_event() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN IF NEW.unit = 'slow' THEN PERFORM pg_sleep(0.6); END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER test_slow_event BEFORE INSERT ON ` + eventTable + ` FOR EACH ROW EXECUTE FUNCTION minecraft.test_slow_event()`,
	} {
		if _, err := p.pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = p.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_slow_event ON `+eventTable)
	})

	done := make(chan error, 1)
	go func() { done <- p.Append(ctx, unit("slow")) }()
	time.Sleep(200 * time.Millisecond)
	if err := p.Append(ctx, unit("fast")); err != nil {
		t.Fatal(err)
	}
	// What a reader sees the moment the later append returns.
	seen, err := p.After(ctx, Mark{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0].Unit != "slow" || seen[1].Unit != "fast" {
		t.Fatalf("a reader saw %v with ids %v before the earlier append committed", len(seen), ids(seen))
	}
}

// One append that never finishes must not hold up every other: the wait is
// bounded, and the batch is held and replayed like one a down database missed.
func TestAppendGivesUpOnAHeldLock(t *testing.T) {
	p := pgStore(t)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, appendLock); err != nil {
		t.Fatal(err)
	}
	f := newFallback()
	f.SetPrimary(p)
	start := time.Now()
	if err := f.Append(ctx, unit("crew-01")); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < lockWait || d > lockWait+time.Second {
		t.Fatalf("waited %v", d)
	}
	if !f.Degraded() || f.Diverted() != 1 {
		t.Fatalf("degraded=%v diverted=%d", f.Degraded(), f.Diverted())
	}
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := f.Append(ctx, unit("crew-02")); err != nil {
		t.Fatal(err)
	}
	got, err := p.After(ctx, Mark{}, 10)
	if err != nil || len(got) != 2 || got[0].Unit != "crew-01" || f.Replayed() != 1 {
		t.Fatalf("%d %v replayed=%d", len(got), err, f.Replayed())
	}
}
