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

func yardScope() *scope.Source {
	return &scope.Source{
		Worlds:    func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(string) (string, bool) { return "alpha", true },
	}
}

func capacityBody(t *testing.T, a *API, path string) string {
	t.Helper()
	mux := http.NewServeMux()
	a.Mount(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Body.String()
}

func TestAMovedUnitBringsNoHistoryFromAPrivateWorld(t *testing.T) {
	mem := events.NewMemory()
	at := time.Now().Add(-time.Minute)
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_done", Severity: events.SevOK, At: at, Payload: []byte(`{"template":"haul","world":"alpha"}`)},
		{Unit: "crew-01", Kind: "task_done", Severity: events.SevOK, At: at, Payload: []byte(`{"template":"goto","world":"beta"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = yardScope().Of
	if body := capacityBody(t, a, "/v1/capacity"); !strings.Contains(body, "haul") || strings.Contains(body, "goto") {
		t.Errorf("%s", body)
	}
}

func TestAnEmptyWorldParameterDoesNotBlankTheAnswerForOthers(t *testing.T) {
	mem := events.NewMemory()
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_done", Severity: events.SevOK, At: time.Now().Add(-time.Minute), Payload: []byte(`{"template":"haul"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = yardScope().Of
	mux := http.NewServeMux()
	a.Mount(mux, nil)
	for _, path := range []string{"/v1/capacity?world=", "/v1/capacity"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if !strings.Contains(rec.Body.String(), "haul") {
			t.Errorf("%s = %s", path, rec.Body)
		}
	}
}

func TestANarrowedAnswerIsNotCachedForEveryone(t *testing.T) {
	mem := events.NewMemory()
	if err := mem.Append(context.Background(), []events.Event{
		{Unit: "crew-01", Kind: "task_done", Severity: events.SevOK, At: time.Now().Add(-time.Minute), Payload: []byte(`{"template":"haul"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	a := NewAPI(mem)
	a.Scope = yardScope().Of
	mux := http.NewServeMux()
	a.Mount(mux, nil)
	for _, c := range []struct {
		path string
		haul bool
	}{{"/v1/capacity?world=nowhere", false}, {"/v1/capacity", true}} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		if strings.Contains(rec.Body.String(), "haul") != c.haul {
			t.Errorf("%s = %s", c.path, rec.Body)
		}
	}
}
