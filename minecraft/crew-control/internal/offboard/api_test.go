package offboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

type gate struct{ signedIn bool }

func (g gate) Require(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.signedIn {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (g gate) Operator(*http.Request) (auth.Operator, bool) {
	return auth.Operator{ID: "op"}, g.signedIn
}

func TestOperatorRoutes(t *testing.T) {
	r := newRig(t)
	chests := []Chest{}
	post := func(g gate, path string) int {
		mux := http.NewServeMux()
		(&API{Tracker: r.c.Tracker, Chests: func(context.Context, string) ([]Chest, error) { return chests, nil }}).MountOperator(mux, g)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/"+path, nil))
		return w.Code
	}
	expect := func(path string, code int) {
		t.Helper()
		if got := post(gate{true}, path); got != code {
			t.Fatalf("%s = %d, want %d", path, got, code)
		}
	}
	if got := post(gate{}, "u1/drain"); got != http.StatusUnauthorized {
		t.Fatalf("signed out = %d", got)
	}
	expect("nobody/drain", http.StatusNotFound)
	// The rig's hello claims no capability, which alone refuses it.
	chests = []Chest{{1, 2, 3}}
	expect("u1/drain", http.StatusConflict)
	chests = nil
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	expect("u1/drain", http.StatusConflict)
	chests = []Chest{{1, 2, 3}}
	expect("u1/retry", http.StatusConflict)
	expect("u1/offboard/abandon-return", http.StatusConflict)
	expect("u1/drain", http.StatusAccepted)
	// Asking again changes nothing, even with the chest since gone.
	chests = nil
	expect("u1/drain", http.StatusAccepted)
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	expect("u1/undrain", http.StatusAccepted)
	r.want(lifecycle.Ready, lifecycle.SignalOff)
}

func TestUndrainIsRefusedWhileTheRegistryMarksRetire(t *testing.T) {
	r, _ := retireRig(t)
	r.step()
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	first, _ := r.c.Tracker.Get("u1")
	at := first.Draining().At

	post := func() *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		(&API{Tracker: r.c.Tracker, Retiring: r.c.Retiring}).MountOperator(mux, gate{true})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/u1/undrain", nil))
		return w
	}
	if w := post(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "take retire off in the registry first") {
		t.Fatalf("undrain while retire: %d %s", w.Code, w.Body)
	}
	rec, _ := r.c.Tracker.Get("u1")
	if rec.Draining() == nil || !rec.Draining().At.Equal(at) {
		t.Fatalf("undrain cleared the drain: %+v", rec.Draining())
	}
	r.step()
	rec, _ = r.c.Tracker.Get("u1")
	if rec.Draining() == nil || !rec.Draining().At.Equal(at) {
		t.Fatalf("a second drain started: %+v", rec.Draining())
	}

	r.restart()
	r.keepRetire()
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	if w := post(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "take retire off in the registry first") {
		t.Fatalf("undrain after restart: %d %s", w.Code, w.Body)
	}

	r.c.Declared = func() []Declared {
		return []Declared{{ID: "u1", World: "w", Retire: false}}
	}
	if w := post(); w.Code != http.StatusAccepted {
		t.Fatalf("undrain after retire was taken off: %d %s", w.Code, w.Body)
	}
	if rec, _ := r.c.Tracker.Get("u1"); rec.Draining() != nil {
		t.Fatalf("drain still held: %+v", rec.Draining())
	}
}

func parkUnit(t *testing.T, r *rig) {
	t.Helper()
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	if err := r.c.Tracker.Drain("u1", "op", r.now); err != nil {
		t.Fatal(err)
	}
	r.step()
	r.returnRun(work.Done, true)
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	if rec, _ := r.c.Tracker.Get("u1"); !rec.Parked {
		t.Fatal("not parked")
	}
}

func TestUnparkPutsAParkedUnitBack(t *testing.T) {
	r := newRig(t)
	parkUnit(t, r)
	mux := http.NewServeMux()
	(&API{Tracker: r.c.Tracker}).MountOperator(mux, gate{true})
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/u1/unpark", nil))
		return w
	}
	if w := post(); w.Code != http.StatusAccepted {
		t.Fatalf("unpark: %d %s", w.Code, w.Body)
	}
	r.want(lifecycle.Provisioning, lifecycle.SignalOff)
	if rec, _ := r.c.Tracker.Get("u1"); rec.Parked || rec.Draining() != nil {
		t.Fatal("drain still held")
	}
	if w := post(); w.Code != http.StatusAccepted {
		t.Fatalf("unpark again: %d %s", w.Code, w.Body)
	}
	r.want(lifecycle.Provisioning, lifecycle.SignalOff)

	r.restart()
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseParked, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	r.want(lifecycle.Provisioning, lifecycle.SignalOff)
}

func TestUnparkIsRefusedWithWhy(t *testing.T) {
	post := func(r *rig, retiring bool, holding Holding) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		api := &API{Tracker: r.c.Tracker, Holding: func(string) (Holding, bool) { return holding, holding.Known }}
		if retiring {
			api.Retiring = func(string) bool { return true }
		}
		api.MountOperator(mux, gate{true})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/u1/unpark", nil))
		return w
	}

	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	if err := r.c.Tracker.Drain("u1", "op", r.now); err != nil {
		t.Fatal(err)
	}
	if w := post(r, false, Holding{}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unit is not parked") {
		t.Fatalf("not parked: %d %s", w.Code, w.Body)
	}

	r = newRig(t)
	parkUnit(t, r)
	if w := post(r, true, Holding{}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "take retire off in the registry first") {
		t.Fatalf("retire: %d %s", w.Code, w.Body)
	}
	if rec, _ := r.c.Tracker.Get("u1"); !rec.Parked {
		t.Fatal("retire refusal unparked")
	}

	if w := post(r, false, Holding{Known: true, Empty: false, Items: "1 stone"}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "still holds items") {
		t.Fatalf("holding items: %d %s", w.Code, w.Body)
	}

	r = newRig(t)
	parkUnit(t, r)
	r.c.Tracker.Tick(r.now, nil, true, nil)
	if rec, _ := r.c.Tracker.Get("u1"); rec.State != lifecycle.Retired {
		t.Fatalf("state %s, want retired", rec.State)
	}
	if w := post(r, false, Holding{}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unit is retired") {
		t.Fatalf("retired: %d %s", w.Code, w.Body)
	}

	r = newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	if err := r.c.Tracker.Drain("u1", "op", r.now); err != nil {
		t.Fatal(err)
	}
	r.step()
	r.returnRun(work.Failed, false)
	r.returnRun(work.Failed, false)
	if err := r.c.Tracker.AbandonReturn("u1", "op", "1 stone", r.now); err != nil {
		t.Fatal(err)
	}
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	if w := post(r, false, Holding{}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "given up on") {
		t.Fatalf("abandoned: %d %s", w.Code, w.Body)
	}
}

func TestAUnitInADuelIsNotDrained(t *testing.T) {
	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	// The duel starts while the request reads the chests.
	fighting := false
	(&API{Tracker: r.c.Tracker, Fighting: func(string) bool { return fighting },
		Chests: func(context.Context, string) ([]Chest, error) {
			fighting = true
			return []Chest{{1, 2, 3}}, nil
		},
	}).MountOperator(mux, gate{true})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/u1/drain", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "duel") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.want(lifecycle.Ready, lifecycle.SignalOff)
}

func TestDrainStatusIsForOperatorsOnly(t *testing.T) {
	r := newRig(t)
	for signedIn, want := range map[bool]int{false: http.StatusUnauthorized, true: http.StatusOK} {
		mux := http.NewServeMux()
		(&API{Tracker: r.c.Tracker}).MountOperator(mux, gate{signedIn})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/units/u1/drain", nil))
		if w.Code != want {
			t.Errorf("signed in %v: %d, want %d", signedIn, w.Code, want)
		}
	}
}

func TestDrainStatusSaysWhenTheGridsCannotBeChecked(t *testing.T) {
	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	for _, unchecked := range []bool{true, false} {
		mux := http.NewServeMux()
		(&API{Tracker: r.c.Tracker, Holding: func(string) (Holding, bool) {
			return Holding{Known: true, Empty: true, GridUnchecked: unchecked}, true
		}}).MountOperator(mux, gate{true})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/units/u1/drain", nil))
		if got := strings.Contains(w.Body.String(), `"grid_unchecked":true`); got != unchecked {
			t.Errorf("unchecked %v: %s", unchecked, w.Body)
		}
	}
}
