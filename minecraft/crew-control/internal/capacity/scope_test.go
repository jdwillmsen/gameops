package capacity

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

func TestCapacityCountsOnlyVisibleWorlds(t *testing.T) {
	mem := events.NewMemory()
	at := time.Now().Add(-time.Minute)
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_done", Severity: events.SevOK, At: at, Payload: []byte(`{"template":"haul"}`)},
		{Unit: "crew-02", Kind: "task_done", Severity: events.SevOK, At: at, Payload: []byte(`{"template":"goto"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = (&scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			return map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id], true
		},
	}).Of
	mux := http.NewServeMux()
	a.Mount(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/capacity", nil))
	if body := rec.Body.String(); !strings.Contains(body, "haul") || strings.Contains(body, "goto") {
		t.Errorf("%d %s", rec.Code, body)
	}
}
