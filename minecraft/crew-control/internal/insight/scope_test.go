package insight

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

type nobody struct{}

func (nobody) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{}, false }

func TestInsightsHideOtherWorlds(t *testing.T) {
	tr := NewTracker()
	tr.Apply(time.Now(), []Finding{{Rule: "R1", Unit: "crew-01"}, {Rule: "R1", Unit: "crew-02"}, {Rule: "R6", World: "beta"}})
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	api := NewAPI(tr)
	api.Scope = src.Of
	mux := http.NewServeMux()
	api.Mount(mux, nobody{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/insights", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "crew-01") || strings.Contains(body, "crew-02") || strings.Contains(body, "beta") {
		t.Errorf("insights = %s", body)
	}
}
