package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/offboard"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

// Every poll answer says whether the unit is draining, and nothing is claimed
// before the history that says so has been read.
func TestEveryPollAnswerCarriesTheDrainSignal(t *testing.T) {
	snap, err := registry.Parse([]byte(testRegistry))
	if err != nil {
		t.Fatal(err)
	}
	life := lifecycle.New(nil)
	mux := http.NewServeMux()
	auth := unitauth.New(unitauth.Config{Shared: "t"})
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), snap.Roster, auth, func(string) {})
	mountDrain(mux, api, &offboard.Controller{Tracker: life}, signedOut{}, func(string) {}, logging.New("info"))

	poll := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/units/crew-01/work?wait=1ms", nil)
		req.Header.Set("Authorization", "Bearer t")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	want := func(signal string) {
		t.Helper()
		w := poll()
		if got := w.Header().Get("X-Crew-Drain"); got != signal {
			t.Fatalf("%d signal %q, want %q", w.Code, got, signal)
		}
	}
	want(lifecycle.SignalUnknown)
	life.Restore(nil, time.Now())
	want(lifecycle.SignalOff)
}

type signedOut struct{}

func (signedOut) Require(h http.Handler) http.Handler          { return h }
func (signedOut) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{}, false }
