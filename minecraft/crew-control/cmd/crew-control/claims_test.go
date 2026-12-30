package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
)

// claimed stores n coal for unit, as a visit would.
func claimed(t *testing.T, s chestclaim.Store, now time.Time, world, unit, item string, n int) {
	t.Helper()
	v := chestclaim.Visit{World: world, Chest: chestclaim.Pos{X: 1, Y: 64, Z: 1}, Unit: unit}
	g, err := s.Begin(context.Background(), v, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.End(context.Background(), v, now, nil, chestclaim.Report{Visit: g.Visit,
		Stored: map[string]int{item: n}, Keep: map[string]int{item: n}}); err != nil {
		t.Fatal(err)
	}
}

func floorAt(t *testing.T, s chestclaim.Store, now time.Time, world string) map[string]int {
	t.Helper()
	v := chestclaim.Visit{World: world, Chest: chestclaim.Pos{X: 1, Y: 64, Z: 1}, Unit: "other"}
	g, err := s.Begin(context.Background(), v, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.End(context.Background(), v, now, nil, chestclaim.Report{Visit: g.Visit}); err != nil {
		t.Fatal(err)
	}
	return g.Floor
}

func TestTendClaimsKeepsSeenUnitsAndFreesReleasedOnes(t *testing.T) {
	s := chestclaim.NewMemory()
	t0 := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, u := range []string{"online", "offline", "retired"} {
		claimed(t, s, t0, "crew-lab", u, "coal_"+u, 4)
	}
	claimed(t, s, t0, "second", "online", "coal_far", 4)
	units := []unitSeen{{World: "crew-lab", ID: "online", Online: true}, {World: "crew-lab", ID: "offline"}, {World: "second", ID: "online"}}
	released := []unitSeen{{World: "crew-lab", ID: "retired"}}
	for now := t0; now.Before(t0.Add(29 * time.Hour)); now = now.Add(time.Minute) {
		if err := tendClaims(context.Background(), s, now, units, released); err != nil {
			t.Fatal(err)
		}
		if now.Equal(t0.Add(23 * time.Hour)) {
			if f := floorAt(t, s, now, "crew-lab"); f["coal_offline"] != 4 || f["coal_retired"] != 0 {
				t.Fatalf("after 23 h: %v", f)
			}
		}
	}
	later := t0.Add(29 * time.Hour)
	if f := floorAt(t, s, later, "crew-lab"); f["coal_online"] != 4 || f["coal_offline"] != 0 {
		t.Fatalf("after 29 h: %v", f)
	}
	// Each world is tended by its own units: the one of that name elsewhere
	// was not seen.
	if f := floorAt(t, s, later, "second"); f["coal_far"] != 0 {
		t.Fatalf("second world: %v", f)
	}
}

// A unit that says hello without sharing chests has its claims dropped, and one
// that says it shares keeps them.
func TestAUnitThatStopsSharingGivesUpItsClaims(t *testing.T) {
	log := logging.New("error")
	units, err := registry.Open("", `[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`, log)
	if err != nil {
		t.Fatal(err)
	}
	roster := units.Snapshot().Roster
	world := roster.Units()[0].World
	mux := http.NewServeMux()
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), roster,
		unitAuthFor("shared-token", "", roster, log), nil)
	claims := &claimStore{}
	tracker := lifecycle.New(func(lifecycle.Change) {})
	tracker.Restore(nil, time.Now())
	tracker.Tick(time.Now(), []lifecycle.Unit{{ID: "crew-01", Name: "Agate", World: world}}, true, nil)
	(&lifecycle.UnitAPI{Tracker: tracker, OnHello: claims.said, Declared: func(id string) (lifecycle.Declaration, bool) {
		return declarationOf(units.Snapshot(), id)
	}}).Mount(api)
	hello := func(capabilities string) {
		r := httptest.NewRequest(http.MethodPost, "/v1/units/crew-01/hello", strings.NewReader(
			`{"name":"Agate","session_id":"0123456789abcdef","phase":"ready","capabilities":`+capabilities+`}`))
		r.Header.Set("Authorization", "Bearer shared-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("hello: %d %s", w.Code, w.Body)
		}
	}
	s := chestclaim.NewMemory()
	now := time.Now()
	claimed(t, s, now, world, "crew-01", "coal", 4)
	tend := func() {
		if err := tendClaims(context.Background(), s, now, nil, claims.released(roster.Units())); err != nil {
			t.Fatal(err)
		}
	}
	hello(`["deposit","shared_chests"]`)
	tend()
	if f := floorAt(t, s, now, world); f["coal"] != 4 {
		t.Fatalf("sharing: %v", f)
	}
	hello(`["deposit"]`)
	tend()
	if f := floorAt(t, s, now, world); f["coal"] != 0 {
		t.Fatalf("no longer sharing: %v", f)
	}
}

type brokenWorld struct{ chestclaim.Store }

func (b brokenWorld) Tend(ctx context.Context, world string, now time.Time, seen, released []string) error {
	if world == "a" {
		return errors.New("down")
	}
	return b.Store.Tend(ctx, world, now, seen, released)
}

func TestOneWorldFailingDoesNotStopTheOthers(t *testing.T) {
	s := chestclaim.NewMemory()
	now := time.Now()
	claimed(t, s, now, "b", "gone", "coal", 4)
	err := tendClaims(context.Background(), brokenWorld{s}, now,
		[]unitSeen{{World: "a", ID: "x", Online: true}}, []unitSeen{{World: "b", ID: "gone"}})
	if err == nil {
		t.Fatal("no error")
	}
	if f := floorAt(t, s, now, "b"); f["coal"] != 0 {
		t.Fatalf("world b was not tended: %v", f)
	}
}

func TestChestRoutesAreBehindTheUnitAuth(t *testing.T) {
	log := logging.New("error")
	units, err := registry.Open("", `[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`, log)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), units.Snapshot().Roster,
		unitAuthFor("shared-token", "", units.Snapshot().Roster, log), nil)
	claims := &claimStore{}
	mountClaims(api, claims, units.Snapshot().Roster, lifecycle.New(nil), log)
	begin := func(token string) int {
		r := httptest.NewRequest(http.MethodPost, "/v1/units/crew-01/chest/begin", strings.NewReader(`{"chest":{"x":1,"y":64,"z":1}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	if got := begin("wrong"); got != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", got)
	}
	if got := begin("shared-token"); got != http.StatusServiceUnavailable {
		t.Fatalf("before there is a store: %d", got)
	}
	claims.set(chestclaim.NewMemory())
	if got := begin("shared-token"); got != http.StatusOK {
		t.Fatalf("with a store: %d", got)
	}
}

// Renewal runs on a tick, so a unit back just inside the day may not be
// renewed until just after it.
func TestAUnitSeenJustInsideTheDayKeepsItsClaim(t *testing.T) {
	ctx := context.Background()
	s := chestclaim.NewMemory()
	t0 := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := t0
	h := &chestclaim.Handler{
		Store: func() chestclaim.Store { return s },
		World: func(string) (string, bool) { return "crew-lab", true },
		Gone:  func(string) []string { return nil },
		Now:   func() time.Time { return clock },
	}
	call := func(f func(http.ResponseWriter, *http.Request, string), unit, body string) map[string]any {
		w := httptest.NewRecorder()
		f(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), unit)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	const chest = `"chest":{"x":1,"y":64,"z":1}`
	visit, _ := call(h.Begin, "away", "{"+chest+"}")["visit"].(string)
	call(h.End, "away", "{"+chest+`,"visit":"`+visit+`","found":{},"stored":{"coal":4},"keep":{"coal":4}}`)

	tick := func(online bool) {
		if err := tendClaims(ctx, s, clock, []unitSeen{{World: "crew-lab", ID: "away", Online: online}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for clock = t0; clock.Before(t0.Add(24 * time.Hour)); clock = clock.Add(time.Minute) {
		tick(false)
	}
	// Back a second before the day was up, and first ticked half a minute on.
	clock = t0.Add(24*time.Hour + 30*time.Second)
	tick(true)
	floor, _ := call(h.Begin, "other", "{"+chest+"}")["floor"].(map[string]any)
	if floor["coal"] != float64(4) {
		t.Fatalf("floor = %v, want 4 coal", floor)
	}
}

// A unit must be able to tell this from a controller with no such route.
func TestAnUndeclaredUnitIsNotAnsweredLikeAMissingRoute(t *testing.T) {
	log := logging.New("error")
	units, err := registry.Open("", `[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`, log)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), units.Snapshot().Roster,
		unitAuthFor("shared-token", "", units.Snapshot().Roster, log), nil)
	mountClaims(api, &claimStore{}, units.Snapshot().Roster, lifecycle.New(nil), log)
	answer := func(path string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer shared-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Header().Get("X-Crew-Chests")
	}
	if code, mark := answer("/v1/units/crew-09/chest/begin"); code != http.StatusNotFound || mark == "" {
		t.Errorf("undeclared unit: %d, marked %q", code, mark)
	}
	if code, mark := answer("/v1/units/crew-09/no/such/route"); code != http.StatusNotFound || mark != "" {
		t.Errorf("missing route: %d, marked %q", code, mark)
	}
}
