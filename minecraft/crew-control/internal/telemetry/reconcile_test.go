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

type swapRoster struct{ atomic.Pointer[roster.Roster] }

func (s *swapRoster) Units() []roster.Unit                 { return s.Load().Units() }
func (s *swapRoster) Has(id string) bool                   { return s.Load().Has(id) }
func (s *swapRoster) Get(id string) (roster.Unit, bool)    { return s.Load().Get(id) }
func (s *swapRoster) NameOf(id string) (string, bool)      { return s.Load().NameOf(id) }
func (s *swapRoster) Resolve(k string) (roster.Unit, bool) { return s.Load().Resolve(k) }
func (s *swapRoster) Worlds() []string                     { return s.Load().Worlds() }

func TestPollerFollowsTheRoster(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"state":{"health":20,"health_known":true}}`))
	}))
	defer up.Close()
	list := func(ids ...string) *roster.Roster {
		var units []roster.Unit
		for _, id := range ids {
			u, err := roster.NewUnit(id, "n"+id[len(id)-1:], up.URL, "", "")
			if err != nil {
				t.Fatal(err)
			}
			units = append(units, u)
		}
		r, err := roster.New(units)
		if err != nil {
			t.Fatal(err)
		}
		return &r
	}
	view := &swapRoster{}
	view.Store(list("crew-01", "crew-02"))
	p := NewPoller(view, up.Client(), time.Second)
	p.tick(context.Background())
	seen := p.Snapshot()[1].Seen

	// A unit added and one removed leave the kept unit's state as it was.
	view.Store(list("crew-03", "crew-02"))
	p.reconcile()
	got := p.Snapshot()
	if len(got) != 2 || got[0].ID != "crew-03" || got[0].Online || got[1].ID != "crew-02" || !got[1].Online || !got[1].Seen.Equal(seen) {
		t.Fatalf("after reload = %+v", got)
	}
	if _, ok := p.Live("crew-01"); ok {
		t.Error("a removed unit is still live")
	}
	p.tick(context.Background())
	if !p.Snapshot()[0].Online {
		t.Error("the added unit was not polled")
	}
}
