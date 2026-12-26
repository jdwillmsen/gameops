package events

import (
	"context"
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

// A database that reads but refuses writes leaves events in memory, and a live
// reader must still be given them.
func TestAfterShowsHeldEventsWhileTheDatabaseReads(t *testing.T) {
	db := NewMemory()
	f := newFallback()
	f.SetPrimary(db)
	if err := f.Append(ctx, batch(time.Now())[:2]); err != nil {
		t.Fatal(err)
	}
	f.SetPrimary(readOnly{db})
	if err := f.Append(ctx, batch(time.Now())[2:4]); err != nil {
		t.Fatal(err)
	}
	got, err := f.After(ctx, Mark{}, 10)
	if err != nil || len(got) != 4 || Held(got[1].ID) || !Held(got[2].ID) {
		t.Fatalf("%v %v", ids(got), err)
	}
	// Both marks move on their own, and the limit holds across the two.
	rest, err := f.After(ctx, Mark{ID: got[1].ID, Held: got[2].ID}, 10)
	if err != nil || len(rest) != 1 || rest[0].ID != got[3].ID {
		t.Fatalf("%v %v", ids(rest), err)
	}
	if few, err := f.After(ctx, Mark{}, 3); err != nil || len(few) != 3 {
		t.Fatalf("%v %v", ids(few), err)
	}
}

type readOnly struct{ *Memory }

func (readOnly) Append(context.Context, []Event) error { return errors.New("read only") }
