package explain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func TestAMovedUnitsPrivateFailuresAreNotExplained(t *testing.T) {
	mem := events.NewMemory()
	at := time.Now().Add(-time.Minute)
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_failed", Severity: events.SevCrit, At: at, Payload: []byte(`{"world":"beta"}`)},
		{Unit: "crew-01", Kind: "task_failed", Severity: events.SevCrit, At: at, Payload: []byte(`{"world":"alpha"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = (&scope.Source{
		Worlds:    func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(string) (string, bool) { return "alpha", true },
	}).Of
	mux := http.NewServeMux()
	a.Mount(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/units/crew-01/explain", nil))
	if !strings.Contains(rec.Body.String(), `"total":1,`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// Two worlds of the same unit are different answers, so the cache must keep
// them apart.
func TestTheExplainCacheKeepsWorldsApart(t *testing.T) {
	mem := events.NewMemory()
	at := time.Now().Add(-time.Minute)
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_failed", Severity: events.SevCrit, At: at, Payload: []byte(`{"world":"alpha"}`)},
		{Unit: "crew-01", Kind: "task_failed", Severity: events.SevCrit, At: at, Payload: []byte(`{"world":"beta"}`)},
		{Unit: "crew-01", Kind: "task_failed", Severity: events.SevCrit, At: at, Payload: []byte(`{"world":"beta"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = (&scope.Source{
		Worlds:    func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta"}} },
		UnitWorld: func(string) (string, bool) { return "alpha", true },
	}).Of
	mux := http.NewServeMux()
	// A nil gate is anonymous, which is the path that uses the cache.
	a.Mount(mux, nil)
	alpha := httptest.NewRecorder()
	mux.ServeHTTP(alpha, httptest.NewRequest("GET", "/v1/units/crew-01/explain?world=alpha", nil))
	beta := httptest.NewRecorder()
	mux.ServeHTTP(beta, httptest.NewRequest("GET", "/v1/units/crew-01/explain?world=beta", nil))
	if !strings.Contains(alpha.Body.String(), `"total":1,`) {
		t.Errorf("alpha: %d %s", alpha.Code, alpha.Body)
	}
	if !strings.Contains(beta.Body.String(), `"total":2,`) {
		t.Errorf("beta: %d %s", beta.Code, beta.Body)
	}
}
