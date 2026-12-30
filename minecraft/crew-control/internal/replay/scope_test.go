package replay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func TestPositionsNeedOneWorld(t *testing.T) {
	s := NewMemory()
	s.WorldOf = func(u string) string { return map[string]string{"crew-01": "alpha", "crew-02": "beta"}[u] }
	_ = s.Append(ctx, track("crew-01", 2, time.Second))
	_ = s.Append(ctx, track("crew-02", 2, time.Second))
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	api := NewAPI(s)
	api.Scope = src.Of
	mux := http.NewServeMux()
	api.MountOperator(mux, gate(true), func(string) bool { return true })
	ask := func(q string) (int, string) {
		req := httptest.NewRequest("GET", "/v1/replay/positions?"+rng(nil)+q, nil)
		req.Header.Set("X-Test-Auth", "yes")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, body := ask(""); code != http.StatusBadRequest {
		t.Errorf("every world = %d %s", code, body)
	}
	if code, body := ask("&world=beta"); code != 200 || strings.Contains(body, "crew-01") || !strings.Contains(body, "crew-02") {
		t.Errorf("beta = %d %s", code, body)
	}
}

// The route is for operators, and the scope is still what decides which worlds
// it answers for, should the two ever disagree.
func TestAWorldOutOfScopeHasNoPositions(t *testing.T) {
	s := NewMemory()
	s.WorldOf = func(string) string { return "beta" }
	_ = s.Append(ctx, track("crew-02", 2, time.Second))
	api := NewAPI(s)
	api.Scope = (&scope.Source{Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} }}).Of
	mux := http.NewServeMux()
	api.MountOperator(mux, gate(true), func(string) bool { return true })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/replay/positions?"+rng(nil)+"&world=beta", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "crew-02") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
