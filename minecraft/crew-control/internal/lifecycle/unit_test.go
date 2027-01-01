package lifecycle

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

const (
	sessionA = "aaaaaaaaaaaa"
	sessionB = "bbbbbbbbbbbb"
)

// withNeighbour declares a second unit that stands in the world throughout, so
// the world's server is plainly up.
func (s *sim) withNeighbour() {
	s.units = append(s.units, Unit{ID: "crew-02", Name: "Basalt", World: "crew-lab"})
	s.others = map[string]Reading{"crew-02": {Reached: true, InWorld: true}}
}

// beating runs like run, with a heartbeat every HeartbeatEvery.
func (s *sim) beating(d time.Duration, r Reading, session string, phase Phase) {
	for i := range int(d / time.Second) {
		if i%int(HeartbeatEvery/time.Second) == 0 {
			s.tr.Beat("crew-01", session, phase, s.degraded, s.now)
		}
		s.run(time.Second, r)
	}
}

// hello brings the unit under test into service the way a current build does.
func (s *sim) hello(session string, phase Phase) State {
	s.t.Helper()
	got, err := s.tr.Hello("crew-01", session, phase, s.degraded, Facts{CrewVersion: "1.2.3", KitRev: "r1", PlayerID: "-12"}, s.now)
	if err != nil {
		s.t.Fatal(err)
	}
	return got
}

func (s *sim) failedAlert() bool {
	r, _ := s.tr.Get("crew-01")
	return r.Exhausted()
}

func inService(t *testing.T) *sim {
	s := newSim(t)
	s.run(2*time.Second, Reading{Reached: true})
	s.hello(sessionA, PhaseReady)
	return s
}

func TestHelloAndPhasesWalkTheStates(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Second, Reading{Reached: true})
	s.hello(sessionA, PhaseKitting)
	if r, _ := s.tr.Get("crew-01"); !r.Held() {
		t.Fatal("a kitting unit is handed tasks")
	}
	if _, err := s.tr.Phase("crew-01", sessionA, PhaseReady, "", s.now); err != nil {
		t.Fatal(err)
	}
	if want := []State{Requested, Provisioning, Joining, Kitting, Ready}; !slices.Equal(s.path(), want) {
		t.Fatalf("path = %v", s.path())
	}
	if f := s.log[len(s.log)-1].Facts; f == nil || f.KitRev != "r1" {
		t.Fatalf("facts = %+v", f)
	}
}

func TestARepeatedHelloAndHeartbeatsWriteNothing(t *testing.T) {
	s := inService(t)
	s.log = nil
	s.hello(sessionA, PhaseReady)
	s.beating(time.Hour, inWorld, sessionA, PhaseReady)
	busy := inWorld
	busy.Working = true
	s.beating(time.Minute, busy, sessionA, PhaseReady)
	if len(s.log) != 0 {
		t.Fatalf("changes = %+v", s.log)
	}
}

func TestANewSessionJoinsAgain(t *testing.T) {
	s := inService(t)
	s.log = nil
	s.beating(time.Second, Reading{Reached: true}, sessionB, PhaseJoining)
	// A poll read before the reconnect is not another one, nor is a request
	// sent before it.
	s.run(time.Second, inWorld)
	s.beating(time.Second, inWorld, sessionA, PhaseJoining)
	if want := []State{Joining}; !slices.Equal(s.path(), want) || s.log[0].Reason != ReasonSessionLost {
		t.Fatalf("changes = %+v", s.log)
	}
	s.hello(sessionB, PhaseReady)
	if s.state() != Ready {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAMissingHeartbeatFailsAndOneRecovers(t *testing.T) {
	s := inService(t)
	// The status poll still answers: losing the unit's own word is enough.
	s.run(LostAfter+2*time.Second, inWorld)
	if r, _ := s.tr.Get("crew-01"); r.State != Failed || r.Reason != ReasonHeartbeatLost {
		t.Fatalf("record = %+v", r)
	}
	s.run(time.Hour, inWorld)
	if s.state() != Failed || s.failedAlert() {
		t.Fatalf("state = %s, alert = %v", s.state(), s.failedAlert())
	}
	s.beating(time.Second, inWorld, sessionA, PhaseReady)
	if s.state() != Ready {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAServerOutageNeverRaisesUnitFailed(t *testing.T) {
	for _, phase := range []Phase{PhaseReady, PhaseKitting} {
		s := newSim(t)
		s.run(2*time.Second, Reading{Reached: true})
		s.hello(sessionA, phase)
		s.beating(3*time.Hour, Reading{Reached: true}, sessionB, PhaseJoining)
		if s.state() != Joining || s.failedAlert() {
			t.Errorf("from %s: state = %s", phase, s.state())
		}
	}
}

func TestAParkedUnitNeverFails(t *testing.T) {
	s := inService(t)
	s.withNeighbour()
	s.beating(time.Second, Reading{Reached: true}, sessionB, PhaseJoining)
	s.beating(3*time.Hour, Reading{Reached: true}, sessionB, PhaseParked)
	if s.state() != Joining {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAUnitThatCannotJoinAWorkingServerFails(t *testing.T) {
	s := inService(t)
	s.withNeighbour()
	s.beating(2*time.Hour, Reading{Reached: true}, sessionB, PhaseJoining)
	if !s.failedAlert() {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAUnitRolledBackToNoHelloIsInferredAgain(t *testing.T) {
	s := inService(t)
	s.beating(2*time.Minute, inWorld, "", "")
	if r, _ := s.tr.Get("crew-01"); r.State != Ready || r.Hello {
		t.Fatalf("record = %+v", r)
	}
}

func TestPhaseNeedsAHelloForTheSession(t *testing.T) {
	s := newSim(t)
	s.run(2*time.Second, Reading{Reached: true})
	if _, err := s.tr.Phase("crew-01", sessionA, PhaseReady, "", s.now); err != ErrNoHello {
		t.Fatalf("err = %v", err)
	}
}

type guard struct{ mux *http.ServeMux }

func (g guard) HandleUnit(pattern string, h func(http.ResponseWriter, *http.Request, string)) {
	g.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { h(w, r, r.PathValue("id")) })
}

func TestHelloRoute(t *testing.T) {
	store := events.NewMemory()
	s := newSim(t)
	s.units[0].Role = "miner"
	s.tr = New(func(c Change) {
		if err := store.Append(context.Background(), []events.Event{Event(c)}); err != nil {
			t.Fatal(err)
		}
	})
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	s.run(2*time.Second, Reading{Reached: true})
	var woken []string
	mux := http.NewServeMux()
	(&UnitAPI{Tracker: s.tr, Wake: func(u string) { woken = append(woken, u) }, Declared: func(string) (Declaration, bool) {
		return Declaration{Unit: s.units[0], Rev: "abc"}, true
	}}).Mount(guard{mux})
	(&API{Tracker: s.tr, History: store.Query, Visible: func(*http.Request, string) bool { return true }}).Mount(mux, nil)

	post := func(path, body string) (int, string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	body := func(extra string) string {
		return `{"session_id":"` + sessionA + `","name":"Agate","phase":"ready",` + extra + `}`
	}
	for extra, want := range map[string]string{
		`"world":"other"`:  `403 {"reason_code":"world_mismatch"}`,
		`"role":"chopper"`: `409 {"field":"role","reason_code":"declaration_mismatch"}`,
		`"name":"Basalt"`:  `409 {"field":"name","reason_code":"declaration_mismatch"}`,
	} {
		code, got := post("/v1/units/crew-01/hello", body(extra))
		if have := fmt.Sprintf("%d %s", code, got); have != want {
			t.Errorf("%s = %s", extra, have)
		}
	}
	if s.state() != Provisioning {
		t.Fatalf("a refused hello moved the unit to %s", s.state())
	}
	if code, _ := post("/v1/units/crew-01/phase", `{"session_id":"`+sessionA+`","phase":"ready"}`); code != http.StatusConflict {
		t.Errorf("phase before hello = %d", code)
	}
	code, got := post("/v1/units/crew-01/hello", body(`"world":"crew-lab","role":"miner","kit_rev":"r1",
		"capabilities":["mine","fell","camera"],"player":{"unique_id":"-99"},"later":true`))
	if code != http.StatusOK || got != `{"state":"ready","world":"crew-lab","heartbeat_s":15,"drain":false,"registry_rev":"abc","was_ready":true}` {
		t.Fatalf("hello = %d %s", code, got)
	}
	if !slices.Equal(woken, []string{"crew-01"}) {
		t.Errorf("woken = %v", woken)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/units/crew-01/lifecycle", nil))
	history := w.Body.String()
	if !strings.Contains(history, `"unit":{"kit_rev":"r1","capabilities":["mine","camera"]}`) || strings.Contains(history, "-99") {
		t.Errorf("history = %s", history)
	}
}

func TestAParkedUnitThatWasLostIsBackWhenHeard(t *testing.T) {
	s := inService(t)
	s.beating(time.Second, Reading{Reached: true}, sessionB, PhaseParked)
	s.run(LostAfter+2*time.Second, Reading{Reached: true})
	if s.state() != Failed {
		t.Fatalf("state = %s", s.state())
	}
	s.beating(time.Second, Reading{Reached: true}, sessionB, PhaseParked)
	if s.state() != Provisioning {
		t.Fatalf("state = %s", s.state())
	}
}

func TestAHelloBeforeAdoptionIsNotAdoptedAsReady(t *testing.T) {
	s := newSim(t)
	s.tr.Restore(nil, s.now)
	s.run(2*time.Second, Reading{Reached: true})
	if got := s.hello(sessionA, PhaseKitting); got != Kitting {
		t.Fatalf("state = %q", got)
	}
	s.beating(time.Minute, inWorld, sessionA, PhaseKitting)
	if s.state() != Kitting {
		t.Fatalf("state = %s", s.state())
	}
}

// A unit that has worked before says ready with what it lacks; one that never
// has keeps saying kitting and is held.
func TestAFailedKitVisitDegradesAUnitThatHasWorkedAndHoldsOneThatHasNot(t *testing.T) {
	s := inService(t)
	s.log = nil
	s.beating(time.Second, Reading{Reached: true}, sessionB, PhaseJoining)
	s.degraded = "kit_no_path"
	s.hello(sessionB, PhaseReady)
	r, _ := s.tr.Get("crew-01")
	if r.State != Ready || r.Held() || r.Degraded != "kit_no_path" {
		t.Fatalf("record = %+v", r)
	}
	if last := s.log[len(s.log)-1]; last.Reason != "kit_no_path" || Event(last).Severity != events.SevWarn {
		t.Errorf("change = %+v", last)
	}
	// It lasts through a reconnect and a restart of this service.
	s.degraded = ""
	s.beating(time.Second, Reading{Reached: true}, sessionA+"0", PhaseJoining)
	fresh := New(nil)
	fresh.Restore([]Change{s.log[len(s.log)-1]}, s.now)
	if got, _ := fresh.Get("crew-01"); got.Degraded != "kit_no_path" || !got.EverReady {
		t.Errorf("restored = %+v", got)
	}
	// A visit that succeeds clears it.
	s.beating(time.Second, inWorld, sessionA+"0", PhaseReady)
	if got, _ := s.tr.Get("crew-01"); got.Degraded != "" {
		t.Errorf("degraded = %q", got.Degraded)
	}

	s = newSim(t)
	s.run(2*time.Second, Reading{Reached: true})
	s.hello(sessionA, PhaseKitting)
	s.beating(kitBudget+2*time.Second, inWorld, sessionA, PhaseKitting)
	r, _ = s.tr.Get("crew-01")
	if r.State != Failed || r.Reason != ReasonKitTimeout || !r.Held() || r.EverReady {
		t.Fatalf("never ready: record = %+v", r)
	}
}

func TestHistoryFromBeforeTheFlagStillSaysAUnitHasWorked(t *testing.T) {
	store := events.NewMemory()
	at := time.Unix(1000, 0)
	for i, c := range []Change{
		{Unit: "crew-01", From: Provisioning, To: Ready},
		{Unit: "crew-01", From: Failed, To: Provisioning},
		{Unit: "crew-02", From: Requested, To: Provisioning},
		// Retired and declared again, never yet ready.
		{Unit: "crew-03", From: Provisioning, To: Ready},
		{Unit: "crew-03", From: Offboarding, To: Retired},
		{Unit: "crew-03", From: Retired, To: Requested},
	} {
		c.At = at.Add(time.Duration(i) * time.Second)
		if err := store.Append(context.Background(), []events.Event{Event(c)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Latest(context.Background(), store.Query, []string{"crew-01", "crew-02", "crew-03"})
	if err != nil {
		t.Fatal(err)
	}
	ever := map[string]bool{}
	for _, c := range got {
		ever[c.Unit] = c.EverReady
	}
	if !ever["crew-01"] || ever["crew-02"] || ever["crew-03"] {
		t.Errorf("ever ready = %v", ever)
	}
}
