package lifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/anon"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

func get(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code, w.Body.String()
}

func TestRoutes(t *testing.T) {
	store := events.NewMemory()
	s := newSim(t)
	s.units = append(s.units, Unit{ID: "crew-02", Name: "Basalt", World: "hidden"})
	tr := New(func(c Change) {
		if err := store.Append(context.Background(), []events.Event{Event(c)}); err != nil {
			t.Fatal(err)
		}
	})
	mux := http.NewServeMux()
	(&API{Tracker: tr, History: store.Query, Visible: func(_ *http.Request, w string) bool { return w != "hidden" }}).Mount(mux, anon.GateFunc(func(r *http.Request) (auth.Operator, bool) {
		return auth.Operator{}, true
	}))
	for _, p := range []string{"/v1/units", "/v1/units/crew-01/lifecycle"} {
		if code, _ := get(t, mux, p); code != http.StatusServiceUnavailable {
			t.Errorf("%s before history = %d", p, code)
		}
	}
	s.tr = tr
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	s.run(time.Minute, inWorld)

	for path, want := range map[string]int{
		"/v1/units":                                 http.StatusOK,
		"/v1/units?state=nonsense":                  http.StatusBadRequest,
		"/v1/units?include_retired=yes":             http.StatusBadRequest,
		"/v1/units/crew-01/lifecycle?limit=0":       http.StatusBadRequest,
		"/v1/units/crew-01/lifecycle?cursor=%21%21": http.StatusBadRequest,
		"/v1/units/crew-02/lifecycle":               http.StatusNotFound,
		"/v1/units/crew-09/lifecycle":               http.StatusNotFound,
	} {
		if code, body := get(t, mux, path); code != want {
			t.Errorf("%s = %d %s", path, code, body)
		}
	}
	_, body := get(t, mux, "/v1/units")
	if !strings.Contains(body, `"state":"ready"`) || strings.Contains(body, "crew-02") {
		t.Errorf("units = %s", body)
	}
	if _, body := get(t, mux, "/v1/units?state=failed"); strings.TrimSpace(body) != "[]" {
		t.Errorf("failed units = %s", body)
	}
	_, first := get(t, mux, "/v1/units/crew-01/lifecycle?limit=1")
	if !strings.Contains(first, `"to":"ready"`) || !strings.Contains(first, `"next":`) {
		t.Errorf("first page = %s", first)
	}
	for _, key := range []string{`"x"`, `"y"`, `"z"`, "pos"} {
		if strings.Contains(first+body, key) {
			t.Errorf("a route carries %s", key)
		}
	}
}

// A unit already recorded ready when it first says hello changes no state, so
// no history row carries what it said.
func TestUnitsCarryWhatAReadyUnitSaysWithoutAChange(t *testing.T) {
	var changes []Change
	s := newSim(t)
	s.tr = New(func(c Change) { changes = append(changes, c) })
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	s.run(time.Minute, inWorld)
	recorded := len(changes)

	facts := Facts{CrewVersion: "1.80.0", Build: "abc123", KitRev: "k7", ServerVersion: "1.26.60.6", Protocol: 800, PlayerID: "12345"}
	if _, err := s.tr.Hello("crew-01", inWorld.SessionID, PhaseReady, "", facts, s.now); err != nil {
		t.Fatal(err)
	}
	if len(changes) != recorded {
		t.Errorf("the hello recorded %v", changes[recorded:])
	}
	mux := http.NewServeMux()
	(&API{Tracker: s.tr, Visible: func(*http.Request, string) bool { return true }}).Mount(mux, anon.GateFunc(func(*http.Request) (auth.Operator, bool) {
		return auth.Operator{}, false
	}))
	_, body := get(t, mux, "/v1/units")
	for _, want := range []string{`"crew_version":"1.80.0"`, `"build":"abc123"`, `"kit_rev":"k7"`, `"server_version":"1.26.60.6"`, `"protocol":800`} {
		if !strings.Contains(body, want) {
			t.Errorf("units lack %s: %s", want, body)
		}
	}
	if strings.Contains(body, "12345") || strings.Contains(body, "player_id") {
		t.Errorf("units carry the player id: %s", body)
	}
	if r, _ := s.tr.Get("crew-01"); r.facts.PlayerID != "12345" {
		t.Errorf("the tracker lost the player id")
	}
}
