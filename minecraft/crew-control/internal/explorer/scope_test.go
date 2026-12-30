package explorer

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func TestExplorerNarrowsByWorldAndHidesRetiredUnits(t *testing.T) {
	a, mem, mux := setup(t, "o")
	a.Units = units{started: true, recs: []lifecycle.Record{
		{Unit: lifecycle.Unit{ID: "crew-01", Name: "Agate", World: "alpha"}, State: lifecycle.Ready},
		{Unit: lifecycle.Unit{ID: "crew-03", Name: "Cobalt", World: "alpha"}, State: lifecycle.Retired},
	}}
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta", "crew-03": "alpha"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	a.Scope = src.Of
	put(t, mem,
		events.Event{Unit: "crew-01", At: t0, Kind: "online", Severity: events.SevInfo},
		events.Event{Unit: "crew-02", At: t0, Kind: "online", Severity: events.SevInfo},
		events.Event{Unit: "crew-03", At: t0, Kind: "offline", Severity: events.SevInfo},
	)
	ask := func(q string) string {
		rec := do(mux, http.MethodGet, "/v1/explorer/events?"+q, "")
		if rec.Code != 200 {
			t.Fatalf("%q = %d %s", q, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	// The test gate signs everyone in; the scope alone decides what is private.
	if body := ask("world=alpha"); !strings.Contains(body, "crew-01") || strings.Contains(body, "crew-02") || strings.Contains(body, "crew-03") || !strings.Contains(body, `"world":"alpha"`) {
		t.Errorf("alpha = %s", body)
	}
	if body := ask("world=alpha&include_retired=true"); !strings.Contains(body, "crew-03") {
		t.Errorf("retired included = %s", body)
	}
	// Naming a retired unit is asking for it.
	if body := ask("unit=crew-03"); !strings.Contains(body, "crew-03") {
		t.Errorf("named = %s", body)
	}
}
