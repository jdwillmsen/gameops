package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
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
	if api.Draining == nil {
		t.Error("the work routes are not told of drains")
	}
}

type signedOut struct{}

func (signedOut) Require(h http.Handler) http.Handler          { return h }
func (signedOut) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{}, false }

type signedIn struct{ signedOut }

func (signedIn) Operator(*http.Request) (auth.Operator, bool) {
	return auth.Operator{ID: "owner"}, true
}

func TestTheDrainRouteRefusesAUnitInADuel(t *testing.T) {
	life := lifecycle.New(nil)
	life.Restore(nil, time.Now())
	life.Tick(time.Now(), []lifecycle.Unit{{ID: "crew-01", Name: "Agate", World: "w"}}, true, nil)
	if _, err := life.Hello("crew-01", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	c := &offboard.Controller{Tracker: life, Fighting: func(string) bool { return true },
		Chests: func(context.Context, string) ([]offboard.Chest, error) {
			return []offboard.Chest{{X: 1, Y: 2, Z: 3}}, nil
		}}
	mountDrain(mux, &work.API{}, c, signedIn{}, func(string) {}, logging.New("error"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/units/crew-01/drain", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "duel") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The squads are told of drains where the controller is built.
func TestADrainingUnitLosesItsSquadPlaceAndItsWork(t *testing.T) {
	life := lifecycle.New(nil)
	life.Restore(nil, time.Now())
	life.Tick(time.Now(), []lifecycle.Unit{{ID: "crew-01", Name: "Agate", World: "w"}}, true, nil)
	squads := squad.NewStore()
	if c := offboarderFor(life, work.NewMemory(), squads, nil, nil, nil, nil, nil, nil, nil); c.Fighting == nil {
		t.Error("a drain is not told of duels")
	}
	squads.Hello(squad.Hello{Unit: "crew-01", Squad: "alpha", Role: "vanguard"})
	if !squads.Member("alpha", "crew-01") {
		t.Fatal("not a member")
	}
	if err := life.Drain("crew-01", "op", time.Now()); err != nil {
		t.Fatal(err)
	}
	if squads.Member("alpha", "crew-01") {
		t.Error("still holds its place")
	}
	busy := busyFor(func(string) bool { return false }, draining(life))
	if !busy("crew-01") {
		t.Error("the scheduler would give it work")
	}
}

func TestReturnChestsAreTheWorldsReturnPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	if err := os.WriteFile(path, []byte(`
worlds:
  - id: lab
    name: Lab
    kind: lab
    server: {host: bedrock.internal, port: 31136}
    level: lab
    places:
      - {id: store, name: Store, kind: area, box: {min: {x: 1, y: 2, z: 3}, max: {x: 2, y: 2, z: 3}}}
    return_place: store
units:
  - {id: crew-01, name: Agate, world: lab, role: miner, url: "http://crew-01:8080"}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	units, err := registry.Open(path, "", logging.New("info"))
	if err != nil {
		t.Fatal(err)
	}
	places := ledger.NewMemory()
	box := ledger.Box{Min: ledger.Pos{X: 1, Y: 2, Z: 3}, Max: ledger.Pos{X: 2, Y: 2, Z: 3}}
	if err := places.PutPlace(context.Background(), ledger.Place{ID: "store", Name: "Store", Kind: "area", Box: box}); err != nil {
		t.Fatal(err)
	}
	var world atomic.Pointer[ledger.Ledger]
	var loaded ledger.Ledger = places
	world.Store(&loaded)
	got, err := returnChests(units, &world)(context.Background(), "lab")
	if err != nil || len(got) != 2 || got[0] != (offboard.Chest{X: 1, Y: 2, Z: 3}) {
		t.Fatalf("chests %v, %v", got, err)
	}
}
