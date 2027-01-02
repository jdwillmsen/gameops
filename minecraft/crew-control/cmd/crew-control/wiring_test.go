package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/heat"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/metrics"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/replay"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
	"github.com/jdwillmsen/gameops/minecraft/pkg/cameraroutes"
)

// routesOf reads the patterns out of the router itself, so that a route added
// anywhere is swept without anyone remembering to list it. The router does not
// export them, hence the walk; the caller checks it found the known ones.
func routesOf(mux *http.ServeMux) []string {
	found, seen := map[string]bool{}, map[uintptr]bool{}
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			if v.Elem().Type().Name() == "pattern" {
				found[v.Elem().FieldByName("str").String()] = true
				return
			}
			walk(v.Elem())
		case reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Map:
			for it := v.MapRange(); it.Next(); {
				walk(it.Value())
			}
		}
	}
	walk(reflect.ValueOf(mux))
	var out []string
	for p := range found {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// What would give the private world away: its ids, its names, a unit's
// position in it and the task only that unit runs.
var privateMarks = []string{"crew-04", "Dolomite", "test-yard", "Test yard", privatePos, "mine_shaft", "yardsquad", "yard_plot"}

// shows is whether a body gives a mark away. The position is looked for as a
// number of its own, because four such digits also turn up in the fraction of
// a timestamp.
func shows(body, mark string) bool {
	if mark == privatePos {
		return privatePosRE.MatchString(body)
	}
	return strings.Contains(body, mark)
}

const privatePos = "4444"

var privatePosRE = regexp.MustCompile(`(^|\D)` + privatePos + `(\D|$)`)

func TestThePrivatePositionIsNotFoundInATimestamp(t *testing.T) {
	if shows(`{"from":"2026-12-31T06:14:44.144448235Z"}`, privatePos) {
		t.Error("a timestamp counts as the private position")
	}
	for _, body := range []string{`{"x":4444}`, `[4444.5,64]`, `[-4444, 7]`} {
		if !shows(body, privatePos) {
			t.Errorf("%s hides the private position", body)
		}
	}
}

type rig struct {
	t      *testing.T
	wiring wiring
	file   string
	units  *registry.Registry
	cookie *http.Cookie
	// extra mounts routes of a test's own beside the program's.
	extra []func(*http.ServeMux)
}

func (g *rig) declare(yard string, units ...string) {
	g.t.Helper()
	y := ""
	if yard != "" {
		y = "\n  - {id: test-yard, name: Test yard, kind: lab, visibility: " + yard + "}"
	}
	body := "worlds:\n  - {id: test-lab, name: Test lab, kind: lab}" + y + "\nunits:\n  - " + strings.Join(units, "\n  - ") + "\n"
	if err := os.WriteFile(g.file, []byte(body), 0o600); err != nil {
		g.t.Fatal(err)
	}
}

// handler builds a fresh one, so no short-lived cache carries an answer from
// one declaration into the next.
func (g *rig) handler() (http.Handler, []string) {
	var mux *http.ServeMux
	h := g.wiring.handler(append(slices.Clone(g.extra), func(m *http.ServeMux) { mux = m })...)
	return h, routesOf(mux)
}

// read takes what a route answers, a stream's first second included.
func (g *rig) read(base, path string, signed bool) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if signed {
		req.AddCookie(g.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

// answered is whether a request was served or turned away as not the reader's.
// Anything else, such as a missing parameter, leaves the route unseen.
func answered(code int) bool {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return code >= http.StatusOK && code < http.StatusBadRequest
}

// sweep reads every anonymous route and answers what is wrong with which: a
// private mark it showed, or that no query got it to answer.
func (g *rig) sweep() map[string]string {
	g.t.Helper()
	h, patterns := g.handler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	var paths []string
	for _, p := range patterns {
		method, path, ok := strings.Cut(p, " ")
		if !ok {
			method, path = "GET", p
		}
		// Metrics are for the cluster: the public route does not list them.
		if method != "GET" || path == "/metrics" {
			continue
		}
		path = strings.NewReplacer("{$}", "", "{file}", "console.js").Replace(path)
		switch {
		case strings.HasPrefix(path, "/v1/squads/{id}"):
			paths = append(paths, strings.Replace(path, "{id}", "yardsquad", 1))
		case strings.Contains(path, "{id}"):
			paths = append(paths, strings.Replace(path, "{id}", "crew-04", 1), strings.Replace(path, "{id}", "crew-02", 1))
		default:
			paths = append(paths, strings.NewReplacer("{unit}", "crew-04", "{rule}", "x").Replace(path))
		}
	}
	for _, want := range []string{"/v1/units/stream", "/v1/squads/stream", "/v1/alerts", "/v1/capacity", "/v1/insights", "/v1/units/crew-04/explain"} {
		if !slices.Contains(paths, want) {
			g.t.Fatalf("the router walk missed %s: %v", want, paths)
		}
	}
	// The unit proxy has its own router behind a path check.
	for _, id := range []string{"crew-04", "Dolomite"} {
		for _, f := range append([]string{"camera", "v1/state", "detail"}, cameraroutes.Files...) {
			if !slices.Contains([]string{"camera", "v1/state", "detail"}, f) {
				f = "v1/camera/" + f
			}
			paths = append(paths, "/units/"+id+"/"+f)
		}
	}
	found := map[string]string{}
	read, codes := map[string]bool{}, map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 12)
	for _, p := range paths {
		for _, q := range []string{"", "?world=test-yard", "?world=test-lab", "?world="} {
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				code, body := g.read(srv.URL, p+q, false)
				mu.Lock()
				defer mu.Unlock()
				read[p], codes[p] = read[p] || answered(code), code
				// What the request itself named is not news to its sender.
				for _, mark := range privateMarks {
					if shows(body, mark) && !strings.Contains(p+q, mark) {
						found[p+q] = "shows " + mark
					}
				}
			}()
		}
	}
	wg.Wait()
	for _, p := range paths {
		if !read[p] {
			found[p] = fmt.Sprintf("was never read, so give the sweep what it asks for: status %d", codes[p])
		}
	}
	return found
}

func wiringRig(t *testing.T) *rig {
	t.Helper()
	log := logging.New("error")
	now := time.Now()
	unit := func(id, name string, x int, template string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/state" {
				_, _ = io.WriteString(w, "camera of "+name)
				return
			}
			fmt.Fprintf(w, `{"version":"1.0.0","unit":{"id":%q,"name":%q},"state":{"spawned":true,"dead":true,"dimension":0,"position":[%d,64,7],"position_known":true,"health":0,"health_known":true,"inventory":[]},
				"tasks":{"current":{"id":"t","template":%q,"state":"running","progress":1,"qty":8},"recent":[]}}`, id, name, x, template)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	urls := []string{unit("crew-01", "Agate", 11, "haul"), unit("crew-02", "Basalt", 22, "goto"), unit("crew-04", "Dolomite", 4444, "mine_shaft")}
	dir := t.TempDir()
	g := &rig{t: t, file: filepath.Join(dir, "registry.yaml")}
	decl := []string{
		`{id: crew-01, name: Agate, world: test-lab, url: "` + urls[0] + `"}`,
		`{id: crew-02, name: Basalt, world: test-lab, url: "` + urls[1] + `"}`,
		`{id: crew-04, name: Dolomite, world: test-yard, url: "` + urls[2] + `"}`,
	}
	g.declare("public", decl...)
	units, err := registry.Open(g.file, "", log)
	if err != nil {
		t.Fatal(err)
	}
	g.units = units
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go units.Run(ctx, 20*time.Millisecond)

	sessionKey, credential := []byte("0123456789abcdef0123456789abcdef"), []byte("a-credential-for-this-test")
	passkeys, _ := json.Marshal([]auth.Passkey{{ID: credential, PublicKey: []byte("k"), UserHandle: []byte("u"), Operator: "owner"}})
	for name, b := range map[string][]byte{"session.key": sessionKey, "passkeys.json": passkeys} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	operators, err := auth.New(auth.Config{Origin: "https://crew.test", DataDir: dir, InvitesDir: t.TempDir(), Operators: `[{"id":"owner","name":"Owner"}]`, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(credential)
	payload, _ := json.Marshal(map[string]any{"op": "owner", "key": base64.RawURLEncoding.EncodeToString(hash[:16]), "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, sessionKey)
	_, _ = mac.Write([]byte(body))
	g.cookie = &http.Cookie{Name: auth.SessionCookie, Value: body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}

	worldOf := func(id string) string { return map[string]string{"crew-04": "test-yard"}[id] }
	labOr := func(id string) string {
		if w := worldOf(id); w != "" {
			return w
		}
		return "test-lab"
	}
	mem := events.NewMemory()
	mem.WorldOf = labOr
	eventLog := &events.Lazy{}
	eventLog.Set(mem)
	eventLog.Connect(mem)
	life := lifecycle.New(func(c lifecycle.Change) {
		_ = mem.Append(ctx, []events.Event{lifecycle.Event(c)})
	})
	store := &work.Lazy{}
	store.Set(work.NewMemory())
	squads := squad.NewStore()
	led := ledger.NewMemory()
	led.WorldOf = labOr
	var world atomic.Pointer[ledger.Ledger]
	var l ledger.Ledger = led
	world.Store(&l)
	poller := telemetry.NewPoller(units, &http.Client{}, 20*time.Millisecond)
	alertEngine := alertsFor(units, alerts.Config{}, now)
	poller.OnPoll = func(at time.Time, states []telemetry.UnitState) { alertEngine.Poll(at, poller.Snapshot(), states) }
	positions := replay.NewFallback(log)
	positions.SetMemoryWorlds(labOr)
	heatmap := heat.New()
	insights := insight.NewTracker()
	g.wiring = wiring{
		units: units, poller: poller, operators: operators, log: log, store: store, squads: squads,
		unitAuth: unitAuthFor("unit-token", "", units, log), offboarder: offboarderFor(life, store, squads, poller, units, &world, nil, alertEngine, nil, log),
		life: life, eventLog: eventLog, recorder: events.NewWriter(eventLog, log), world: &world, sched: &atomic.Pointer[jobs.Scheduler]{},
		heatmap: heatmap, positions: positions, auditPool: &atomic.Pointer[pgxpool.Pool]{}, alerts: alertEngine,
		insights: insights, fleet: metrics.New([]string{"crew-01"}),
	}
	// Set by the first build, before anything polls or streams.
	h, _ := g.handler()
	go poller.Run(ctx)

	for _, id := range []string{"crew-01", "crew-02", "crew-04"} {
		template, w := map[string]string{"crew-01": "haul", "crew-02": "goto", "crew-04": "mine_shaft"}[id], labOr(id)
		if err := mem.Append(ctx, []events.Event{
			{Unit: id, Kind: "task_done", Severity: events.SevOK, At: now.Add(-time.Minute), Payload: []byte(`{"template":"` + template + `","world":"` + w + `"}`)},
			{Unit: id, Kind: "task_failed", Severity: events.SevCrit, At: now.Add(-time.Minute), Payload: []byte(`{"template":"` + template + `","world":"` + w + `"}`)},
		}); err != nil {
			t.Fatal(err)
		}
		x := map[string]float64{"crew-01": 11, "crew-02": 22, "crew-04": 4444}[id]
		heatmap.Add(id, now, x, 7, false)
		_ = positions.Append(ctx, []replay.Sample{{Unit: id, At: now.Add(-time.Minute), X: x, Y: 64, Z: 7}})
		if err := led.Observe(ctx, id, now, ledger.Pos{X: int(x) % 400, Y: 64, Z: 7}, map[string]int{"stone_" + strings.ReplaceAll(id, "-", ""): 1}, false); err != nil {
			t.Fatal(err)
		}
	}
	// crew-02 once played in the yard: its history comes with it, and a route
	// that judges it by where it is now would publish what it did there.
	if err := mem.Append(ctx, []events.Event{
		{Unit: "crew-02", Kind: "task_done", Severity: events.SevOK, At: now.Add(-2 * time.Minute), Payload: []byte(`{"template":"yard_plot","world":"test-yard"}`)},
		{Unit: "crew-02", Kind: "task_failed", Severity: events.SevCrit, At: now.Add(-2 * time.Minute), Payload: []byte(`{"template":"yard_plot","world":"test-yard"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	insights.Apply(now, []insight.Finding{{Rule: "R1", Unit: "crew-01"}, {Rule: "R1", Unit: "crew-04"}, {Rule: "R6", World: "test-yard"}})
	for squadID, id := range map[string]string{"labsquad": "crew-01", "yardsquad": "crew-04"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/squads/"+squadID+"/hello", strings.NewReader(`{"unit":"`+id+`","role":"vanguard"}`))
		req.Header.Set("Authorization", "Bearer unit-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			t.Fatalf("squad hello %d %s", rec.Code, rec.Body)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := poller.Snapshot()
		if len(s) == 3 && s[0].Online && s[1].Online && s[2].Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("units never came online")
		}
		time.Sleep(10 * time.Millisecond)
	}
	life.Restore(nil, now.Add(-time.Hour))
	tickLifecycle(time.Now(), life, units, poller)
	return g
}

func (g *rig) waitFor(what string, ok func(*registry.Snapshot) bool) {
	g.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok(g.units.Snapshot()) {
		if time.Now().After(deadline) {
			g.t.Fatal("registry never showed " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A route that only refuses what it was asked has shown nothing to check, so
// the sweep must not pass it.
func TestTheSweepFailsARouteItCannotRead(t *testing.T) {
	g := wiringRig(t)
	needs := func(param string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get(param) == "" {
				http.Error(w, param+" is required", http.StatusBadRequest)
			}
		}
	}
	g.extra = append(g.extra, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/needs-since", needs("since"))
		mux.HandleFunc("GET /v1/needs-world", needs("world"))
	})
	found := g.sweep()
	if found["/v1/needs-since"] == "" {
		t.Error("a route that answered 400 to every query passed the sweep")
	}
	// Refused without a world, but read with one.
	if what := found["/v1/needs-world"]; what != "" {
		t.Errorf("/v1/needs-world %s", what)
	}
}

// redeclare rewrites the registry with the same units and the yard as said,
// and waits for it to be read.
func (g *rig) redeclare(yard string) []string {
	g.t.Helper()
	var decl []string
	for _, u := range g.units.Units() {
		decl = append(decl, fmt.Sprintf(`{id: %s, name: %s, world: %s, url: %q}`, u.ID, u.Name, u.World, u.URL.String()))
	}
	g.declare(yard, decl...)
	g.waitFor("the yard "+yard, func(s *registry.Snapshot) bool { w, _ := s.World("test-yard"); return w.Visibility == yard })
	return decl
}

// Each route that names a world's units is checked with the world public, so
// the sweep is known to be able to see it, then private, then gone.
func TestEveryAnonymousRouteHidesAPrivateWorld(t *testing.T) {
	g := wiringRig(t)

	seen := g.sweep()
	for p, what := range seen {
		if !strings.HasPrefix(what, "shows ") {
			t.Errorf("public: %s %s", p, what)
		}
	}
	for _, p := range []string{
		"/v1/units/stream", "/v1/units", "/v1/worlds", "/v1/alerts", "/v1/alerts/stream", "/v1/squads", "/v1/squads/stream",
		"/v1/insights", "/v1/capacity", "/units/crew-04/v1/state", "/units/crew-04/camera",
	} {
		if seen[p] == "" {
			t.Errorf("%s shows nothing of a public world, so hiding it would prove nothing", p)
		}
	}

	t.Run("operators only", func(t *testing.T) {
		g.signedInViews(t)
	})

	decl := g.redeclare(registry.VisibilityOperators)
	for p, what := range g.sweep() {
		t.Errorf("private: %s %s", p, what)
	}
	g.explainCountsOnlyWhatIsVisible()

	// The yard and its unit go, and a unit leaves the public lab with them.
	g.declare("", decl[0])
	g.waitFor("the yard gone", func(s *registry.Snapshot) bool {
		_, ok := s.World("test-yard")
		return !ok && len(s.Roster.Units()) == 1
	})
	for p, what := range g.sweep() {
		t.Errorf("removed: %s %s", p, what)
	}
	h, _ := g.handler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	if _, body := g.read(srv.URL, "/v1/capacity", false); !strings.Contains(body, `"goto"`) {
		t.Errorf("a unit removed from a public world lost its history: %s", body)
	}
}

// signedInViews checks, with both worlds public, the narrowing only an
// operator's routes can show.
func (g *rig) signedInViews(t *testing.T) {
	h, _ := g.handler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	window := "since=" + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + "&until=" + time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	for _, mixed := range []string{"/v1/heatmap", "/v1/replay/positions?" + window} {
		if code, body := g.read(srv.URL, mixed, true); code != http.StatusBadRequest {
			t.Errorf("%s with two worlds = %d %.200s", mixed, code, body)
		}
	}
	for path, want := range map[string]string{
		"/v1/units/stream?world=test-lab":               "crew-01",
		"/v1/units?world=test-lab":                      "crew-01",
		"/v1/events?world=test-lab":                     "crew-01",
		"/v1/explorer/events?world=test-lab":            "crew-01",
		"/v1/explorer/unit-names?world=test-lab":        "Agate",
		"/v1/heatmap?world=test-lab":                    "cells",
		"/v1/replay/positions?world=test-lab&" + window: "crew-01",
		"/v1/places?world=test-lab":                     "stone_crew01",
	} {
		code, body := g.read(srv.URL, path, true)
		if !strings.Contains(body, want) {
			t.Errorf("%s = %d without %s: %.300s", path, code, want, body)
		}
		for _, mark := range []string{"crew-04", "Dolomite", privatePos, "[1111,", "mine_shaft"} {
			if shows(body, mark) {
				t.Errorf("%s shows %s", path, mark)
			}
		}
	}
}

// The explainer answers in counts and ids, which no mark in a sweep matches.
func (g *rig) explainCountsOnlyWhatIsVisible() {
	g.t.Helper()
	h, _ := g.handler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	// The unit that moved has one failure in the lab and one in the yard.
	if _, body := g.read(srv.URL, "/v1/units/crew-02/explain", false); !strings.Contains(body, `"total":1,`) {
		g.t.Errorf("explain counts another world's failures: %.300s", body)
	}
}

// An event a unit reports is stored with the world that unit plays in, so a
// later move cannot rewrite where it happened.
func TestAReportedUnitEventKeepsTheUnitsWorld(t *testing.T) {
	g := wiringRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go g.wiring.recorder.Run(ctx)
	h, _ := g.handler()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	body := `{"kind":"kit_failed","at":"` + time.Now().UTC().Format(time.RFC3339) + `","reason_code":"kit_no_path"}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/units/crew-04/unit-events", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer unit-token")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("unit-events = %d", res.StatusCode)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		page, err := g.wiring.eventLog.Query(context.Background(), events.Query{Unit: "crew-04", Kind: "kit_failed"})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Events {
			if e.World() == "test-yard" {
				return
			}
			if e.World() != "" {
				t.Fatalf("world = %q, want test-yard", e.World())
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the reported event never stored the unit's world")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
