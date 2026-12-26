package events

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// An id made up while the database is away must not be one the database has
// given out, or will, and must stay with its event while replays fail: a live
// reader tells events apart by it.
func TestHeldEventsKeepIDsOfTheirOwn(t *testing.T) {
	f := newFallback()
	f.SetPrimary(failing{errors.New("down")})
	now := time.Now()
	if err := f.Append(ctx, batch(now)[:2]); err != nil {
		t.Fatal(err)
	}
	before := ids(mustQuery(t, f, Query{Asc: true}))
	// Above anything a table will reach, below where a browser rounds.
	if slices.Min(before) < 1<<52 || slices.Max(before) >= 1<<53 {
		t.Fatalf("held ids %v", before)
	}
	if err := f.Append(ctx, batch(now)[2:3]); err != nil {
		t.Fatal(err)
	}
	after := ids(mustQuery(t, f, Query{Asc: true}))
	for _, id := range before {
		if !slices.Contains(after, id) {
			t.Fatalf("a failed replay renumbered held events: %v then %v", before, after)
		}
	}
}
