package alerts

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

type openGate struct{}

func (openGate) Require(h http.Handler) http.Handler { return h }

func TestListHidesUnitsOutOfScope(t *testing.T) {
	now := time.Now()
	cfg, _ := ParseConfig("")
	e := NewEngine(cfg, now)
	e.Poll(now, []telemetry.Status{{ID: "crew-01", Online: true, Dead: true}, {ID: "crew-02", Online: true, Dead: true}},
		[]telemetry.UnitState{{ID: "crew-01", State: telemetry.StateDead}, {ID: "crew-02", State: telemetry.StateDead}})
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	api := NewAPI(e)
	api.Scope = src.Of
	mux := http.NewServeMux()
	api.MountOperator(mux, openGate{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/alerts", nil))
	if body := rec.Body.String(); !strings.Contains(body, "crew-01") || strings.Contains(body, "crew-02") {
		t.Errorf("alerts = %s", body)
	}
}
