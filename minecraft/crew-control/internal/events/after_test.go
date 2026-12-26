package events

import (
	"slices"
	"testing"
	"time"
)

func ids(es []Event) []int64 {
	out := make([]int64, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

// reading by id has to work the same over every store a tail can be given.
func checkAfter(t *testing.T, s Store) {
	t.Helper()
	r := s.(IDReader)
	now := time.Now()
	for _, age := range []time.Duration{0, time.Hour, time.Minute} {
		if err := s.Append(ctx, []Event{{Unit: "crew-01", At: now.Add(-age), Kind: "online", Severity: SevOK}}); err != nil {
			t.Fatal(err)
		}
	}
	last, err := r.LastID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all, err := r.After(ctx, Mark{}, 10)
	if err != nil || len(all) != 3 || !slices.IsSorted(ids(all)) || all[2].ID != last {
		t.Fatalf("%v last=%d %v", ids(all), last, err)
	}
	page, err := r.After(ctx, Mark{ID: all[0].ID}, 1)
	if err != nil || len(page) != 1 || page[0].ID != all[1].ID {
		t.Fatalf("%v %v", ids(page), err)
	}
}

func TestAfterReadsByID(t *testing.T) {
	t.Run("memory", func(t *testing.T) { checkAfter(t, NewMemory()) })
	t.Run("lazy over fallback", func(t *testing.T) {
		f := newFallback()
		f.SetPrimary(NewMemory())
		l := &Lazy{}
		l.Set(f)
		checkAfter(t, l)
	})
	t.Run("postgres", func(t *testing.T) { checkAfter(t, pgStore(t)) })
}
