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

// A restart during an outage must not hand out ids from before it again.
func TestHeldIDsStartAtTheStartTime(t *testing.T) {
	from := time.Now().Unix()
	f := newFallback()
	if err := f.Append(ctx, batch(time.Now())[:1]); err != nil {
		t.Fatal(err)
	}
	if id := mustQuery(t, f, Query{})[0].ID; id <= heldBase+from<<20 {
		t.Fatalf("held id %d does not carry the start time", id)
	}
}

func TestFallbackLastIDNeverComesFromMemory(t *testing.T) {
	f := newFallback()
	f.SetPrimary(failing{errors.New("down")})
	if err := f.Append(ctx, batch(time.Now())); err != nil {
		t.Fatal(err)
	}
	if id, err := f.LastID(ctx); err == nil {
		t.Fatalf("made up %d", id)
	}
}

// A trim leaves memory in the events' own order, which is not the ids'.
func TestMemoryReadsInIDOrderAfterATrim(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	for i := range 4 {
		if err := m.Append(ctx, []Event{{Unit: "crew-01", At: now.Add(-time.Duration(i) * time.Minute), Kind: "online", Severity: SevOK}}); err != nil {
			t.Fatal(err)
		}
	}
	m.trim(3, fallbackBytes)
	got, err := m.After(ctx, Mark{}, 10)
	if err != nil || !slices.IsSorted(ids(got)) || len(got) != 3 {
		t.Fatalf("%v %v", ids(got), err)
	}
}
