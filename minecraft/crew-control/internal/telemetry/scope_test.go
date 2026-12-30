package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func TestStreamCarriesOnlyTheRequestedAndVisibleWorlds(t *testing.T) {
	one, two := newFakeUnit(t, stateKnownWithTask), newFakeUnit(t, stateKnownWithTask)
	p := startPoller(t, rosterFor(t, one.server.URL, two.server.URL), 20*time.Millisecond)
	waitFor(t, "online", func() bool { s := p.Snapshot(); return s[0].Online && s[1].Online })
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	p.Scope = src.Of
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/units/stream", p.StreamHandler(authedByHeader))
	// The stream helper owns the path, so the query is added on this side.
	mux.HandleFunc("/beta/v1/units/stream", func(w http.ResponseWriter, r *http.Request) {
		r.URL.RawQuery = "world=beta"
		p.StreamHandler(authedByHeader)(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	op := http.Header{"X-Test-Auth": {"yes"}}

	anon := rawStream(t, srv.URL, nil)
	if got := nextNamed(t, anon, "units"); !strings.Contains(got, "crew-01") || strings.Contains(got, "crew-02") {
		t.Errorf("anonymous units = %s", got)
	}
	asked := rawStream(t, srv.URL+"/beta", nil)
	if got := nextNamed(t, asked, "units"); got != "[]" {
		t.Errorf("anonymous asking for the private world = %s", got)
	}
	all := rawStream(t, srv.URL, op)
	if got := nextNamed(t, all, "units"); !strings.Contains(got, "crew-01") || !strings.Contains(got, "crew-02") {
		t.Errorf("operator units = %s", got)
	}
	// Two worlds' coordinates must never reach one map.
	if got := nextNamed(t, all, "positions"); got != "[]" {
		t.Errorf("positions with every world = %s", got)
	}
	picked := rawStream(t, srv.URL+"/beta", op)
	if got := nextNamed(t, picked, "units"); strings.Contains(got, "crew-01") || !strings.Contains(got, "crew-02") {
		t.Errorf("picked units = %s", got)
	}
	if got := nextNamed(t, picked, "positions"); strings.Contains(got, "crew-01") || !strings.Contains(got, "crew-02") {
		t.Errorf("picked positions = %s", got)
	}
}

func TestJobsNarrowToTheScope(t *testing.T) {
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	s := src.Of(httptest.NewRequest("GET", "/", nil))
	in := `{"jobs":[{"id":"a","steps":[{"unit":"crew-01"}]},{"id":"b","steps":[{"unit":"crew-01"},{"unit":"crew-02"}]},{"id":"c","steps":[]}]}`
	got, ok := scopeJobs([]byte(in), s)
	if !ok || !strings.Contains(string(got), `"id":"a"`) || strings.Contains(string(got), `"id":"b"`) || strings.Contains(string(got), `"id":"c"`) {
		t.Errorf("jobs = %s", got)
	}
}
