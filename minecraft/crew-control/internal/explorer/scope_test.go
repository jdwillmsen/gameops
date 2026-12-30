package explorer

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestUnitNamesAndTheTailStayInTheAskedWorld(t *testing.T) {
	a, mem, mux := setup(t, "o")
	a.every = 10 * time.Millisecond
	a.Units = units{started: true, recs: []lifecycle.Record{
		{Unit: lifecycle.Unit{ID: "crew-01", Name: "Agate", World: "alpha"}, State: lifecycle.Ready},
		{Unit: lifecycle.Unit{ID: "crew-02", Name: "Basalt", World: "beta"}, State: lifecycle.Ready},
	}}
	a.Scope = (&scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta"}} },
		UnitWorld: func(id string) (string, bool) {
			return map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id], true
		},
		Signed: func(*http.Request) bool { return true },
	}).Of
	rec := do(mux, http.MethodGet, "/v1/explorer/unit-names?world=alpha", "")
	if body := rec.Body.String(); !strings.Contains(body, "Agate") || strings.Contains(body, "Basalt") {
		t.Errorf("names = %s", body)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/explorer/tail?world=alpha", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	// The greeting says the tail has taken its place, so what follows is new.
	if !lines.Scan() {
		t.Fatal("no greeting")
	}
	put(t, mem,
		events.Event{Unit: "crew-02", At: t0, Kind: "online", Severity: events.SevInfo},
		events.Event{Unit: "crew-01", At: t0, Kind: "online", Severity: events.SevInfo},
	)
	for lines.Scan() {
		if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
			if !strings.Contains(data, "crew-01") || strings.Contains(data, "crew-02") {
				t.Errorf("tail = %s", data)
			}
			return
		}
	}
	t.Fatal("the tail sent nothing")
}
