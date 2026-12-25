package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

func TestAStoppedUnitIsNotPolledAndReadsAsStopped(t *testing.T) {
	var polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		polls.Add(1)
		_, _ = w.Write([]byte(`{"state":{"health":20,"health_known":true}}`))
	}))
	defer up.Close()
	list := func(stopped bool) *roster.Roster {
		u, err := roster.NewUnit("crew-01", "Agate", up.URL, "", "")
		if err != nil {
			t.Fatal(err)
		}
		u.Stopped = stopped
		r, err := roster.New([]roster.Unit{u})
		if err != nil {
			t.Fatal(err)
		}
		return &r
	}
	view := &swapRoster{}
	view.Store(list(false))
	p := NewPoller(view, up.Client(), time.Second)
	var states []UnitState
	var born []Born
	p.OnPoll = func(_ time.Time, s []UnitState) { states = s }
	p.OnEvents = func(b []Born) { born = append(born, b...) }
	p.tick(context.Background())

	view.Store(list(true))
	born = nil
	for range offlineAfter + 1 {
		p.tick(context.Background())
	}
	got := p.Snapshot()[0]
	if !got.Stopped || got.Online || got.Health != nil {
		t.Errorf("status = %+v", got)
	}
	if states[0].State != StateStopped {
		t.Errorf("state = %q", states[0].State)
	}
	if polls.Load() != 1 {
		t.Errorf("polled %d times, want only the one before it was stopped", polls.Load())
	}
	if len(born) != 0 {
		t.Errorf("events = %+v", born)
	}

	view.Store(list(false))
	p.tick(context.Background())
	if got := p.Snapshot()[0]; got.Stopped || !got.Online {
		t.Errorf("started again = %+v", got)
	}
}
