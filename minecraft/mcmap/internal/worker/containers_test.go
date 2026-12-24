package worker

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type fakeContainerView struct {
	dirs []string
	ats  []time.Time
	err  error
}

func (f *fakeContainerView) Refresh(dbDir string, at time.Time) error {
	f.dirs, f.ats = append(f.dirs, dbDir), append(f.ats, at)
	return f.err
}

// A reader that cannot open a snapshot costs the cycle nothing else.
func TestCycleGivesTheContainerReaderEachSnapshot(t *testing.T) {
	r := &fakeRenderer{}
	w := newWorker(&fakeSyncer{}, r, "")
	view := &fakeContainerView{err: errors.New("no such table")}
	w.Containers = view
	if got := w.Cycle(context.Background(), noon); got != Applied || len(r.rendered) != 3 {
		t.Fatalf("outcome %v, rendered %v", got, r.rendered)
	}
	if len(view.dirs) != 1 || view.dirs[0] != filepath.Join("/data/mirror", "FWB", "db") || !view.ats[0].Equal(noon) {
		t.Errorf("opened %v at %v", view.dirs, view.ats)
	}
}
