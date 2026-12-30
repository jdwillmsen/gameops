package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/gather"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/heat"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/metrics"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

func TestServerRefusesUncleanUnitPathsWithoutRedirect(t *testing.T) {
	var upstream atomic.Int32
	unit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstream.Add(1)
		fmt.Fprint(w, "unit body")
	}))
	defer unit.Close()
	units, err := roster.Parse(fmt.Sprintf(`[{"id":"crew-01","name":"Agate","url":%q}]`, unit.URL))
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, auth.Disabled().Operator, logging.New("error"))

	for _, p := range []string{
		"/units/crew-01/./camera",
		"/units//camera",
		"/units/crew-01//camera",
		"/units/crew-01/v1/camera/../../v1/tasks",
		"/units/crew-01/v1/camera/../../camera",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d (location %q), want 404", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	if n := upstream.Load(); n != 0 {
		t.Fatalf("upstream saw %d requests, want 0", n)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/units/crew-01/camera", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "unit body" || upstream.Load() != 1 {
		t.Fatalf("clean path: status %d body %q upstream %d", rec.Code, rec.Body, upstream.Load())
	}
}

func TestMetricsAnswerOnTheListenerAndNeverThroughTheProxy(t *testing.T) {
	var upstream atomic.Int32
	unit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.Add(1)
		_, _ = fmt.Fprint(w, "unit body for "+r.URL.Path)
	}))
	defer unit.Close()
	units, err := roster.Parse(fmt.Sprintf(`[{"id":"crew-01","name":"Agate","url":%q}]`, unit.URL))
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, auth.Disabled().Operator, logging.New("error"),
		mountMetrics(metrics.New([]string{"crew-01"})))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "crew_fleet_units") {
		t.Fatalf("/metrics: status %d body %.200q", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /metrics: status %d, want 405", rec.Code)
	}

	// Under /units/ the proxy answers, and it forwards only its allow-list: a
	// metrics path must neither reach the unit nor return the fleet's series.
	for _, p := range []string{
		"/units/crew-01/metrics",
		"/units/crew-01/v1/metrics",
		"/units/metrics",
		"/units/crew-01/../metrics",
		"/units/crew-01/metrics/",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "crew_fleet") {
			t.Errorf("%s: status %d body %.100q, want a bare 404", p, rec.Code, rec.Body)
		}
	}
	if n := upstream.Load(); n != 0 {
		t.Fatalf("a metrics path reached the unit %d times", n)
	}
}

func TestServerRoutesConsoleAndRemovedList(t *testing.T) {
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"}]`)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, auth.Disabled().Operator, logging.New("error"))
	for path, want := range map[string]int{
		"/":         http.StatusOK,
		"/healthz":  http.StatusOK,
		"/camera":   http.StatusFound,
		"/v1/units": http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: status %d, want %d", path, rec.Code, want)
		}
	}
}

// The expected value is assembled rather than written as one literal: a
// complete postgres:// URI with an embedded password is what secret scanners
// are built to find, and a fixture that trips them on every push trains people
// to wave the scanner through.
func TestPostgresDSNFromEnv(t *testing.T) {
	const (
		user = "crew"
		pass = "p/ss@w:rd"
		host = "db.internal"
	)
	t.Setenv("PG_HOST", "")
	if dsn, err := postgresDSN(); dsn != "" || err != nil {
		t.Fatalf("unset host: %q %v", dsn, err)
	}
	t.Setenv("PG_HOST", host)
	t.Setenv("PG_PORT", "6432")
	t.Setenv("PG_DATABASE", "gameops")
	t.Setenv("PG_USERNAME", user)
	t.Setenv("PG_PASSWORD", pass)
	dsn, err := postgresDSN()
	if err != nil {
		t.Fatal(err)
	}
	if want := "postgres://" + user + ":" + url.QueryEscape(pass) + "@" + host + ":6432/gameops?sslmode=require"; dsn != want {
		t.Fatalf("dsn %q, want %q", dsn, want)
	}
	// Raw @ / : in the password would re-parse as URL structure.
	if userinfo := strings.TrimPrefix(dsn[:strings.LastIndex(dsn, "@")], "postgres://"+user+":"); strings.ContainsAny(userinfo, "@/:") {
		t.Fatalf("raw password characters survived into the DSN: %q", userinfo)
	}
	t.Setenv("PG_PORT", "nope")
	if _, err := postgresDSN(); err == nil {
		t.Fatal("bad port accepted")
	}
}

func TestUnitWorkRoutesAreMounted(t *testing.T) {
	units, _ := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`)
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, auth.Disabled().Operator, logging.New("error"),
		func(mux *http.ServeMux) { work.Routes(mux, &work.Lazy{}, units, "tok", nil) })
	req := httptest.NewRequest(http.MethodGet, "/v1/units/crew-01/work?wait=1s", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503 while the store is not connected", rec.Code)
	}
}

func TestUnsetPostgresLeavesWorkRoutesDownUnlessMemoryIsChosen(t *testing.T) {
	log := logging.New("error")
	enqueue := func(s *work.Lazy) error {
		_, err := s.Enqueue(context.Background(), "crew-01", work.KindCommand, []byte(`{"name":"stop"}`), "op")
		return err
	}

	unconfigured := &work.Lazy{}
	openStore(context.Background(), nil, nil, unconfigured, &atomic.Pointer[ledger.Ledger]{}, &atomic.Pointer[jobs.Scheduler]{}, &events.Lazy{}, telemetry.NewPoller(roster.Roster{}, &http.Client{}, time.Second), nil, nil, nil, "", false, log, nil) // returns at once
	if err := enqueue(unconfigured); !errors.Is(err, work.ErrUnavailable) {
		t.Fatalf("unconfigured store: %v, want ErrUnavailable", err)
	}

	mem := &work.Lazy{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var world atomic.Pointer[ledger.Ledger]
	seeds := []ledger.Place{{ID: "home-chest", Name: "Home", Kind: ledger.KindChest,
		Box: ledger.Box{Min: ledger.Pos{X: 1, Y: 64, Z: 2}, Max: ledger.Pos{X: 1, Y: 64, Z: 2}}}}
	go func() {
		openStore(ctx, nil, nil, mem, &world, &atomic.Pointer[jobs.Scheduler]{}, &events.Lazy{}, telemetry.NewPoller(roster.Roster{}, &http.Client{}, time.Second), nil, nil, seeds, "", true, log, nil)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for enqueue(mem) != nil {
		if time.Now().After(deadline) {
			t.Fatal("memory store never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	l := world.Load()
	if l == nil {
		t.Fatal("ledger not published with the store")
	}
	if _, ok, err := (*l).Place(context.Background(), "home-chest"); err != nil || !ok {
		t.Fatalf("seed place missing: ok=%v err=%v", ok, err)
	}
	cancel()
	<-done
}

func TestSeenReachesTheLedgerAndTheLogHoldsNoCoordinates(t *testing.T) {
	// The logger binds os.Stdout when built, so swap it first.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	real := os.Stdout
	os.Stdout = w
	log := logging.New("info")
	os.Stdout = real
	var world atomic.Pointer[ledger.Ledger]
	hook := observeSeen(&world, log)
	var s work.Seen
	s.Chest.X, s.Chest.Y, s.Chest.Z = -12, 100, 5
	s.Items = map[string]int{"coal": 7}
	s.At = time.Now()

	hook("crew-01", s) // no ledger yet: dropped, not a panic
	var l ledger.Ledger = ledger.NewMemory()
	world.Store(&l)
	hook("crew-01", s)

	st, err := l.Stock(context.Background(), "chest-m12-100-5")
	if err != nil || len(st) != 1 || st[0].Count != 7 {
		t.Fatalf("stock %v err=%v", st, err)
	}
	_ = w.Close()
	raw, _ := io.ReadAll(r)
	out := string(raw)
	if !strings.Contains(out, "stock_observed") || !strings.Contains(out, `"place":"unnamed"`) {
		t.Errorf("log %q", out)
	}
	// Judge parsed fields, not substrings: a timestamp may legitimately hold "100".
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		lines++
		for k, v := range rec {
			switch v := v.(type) {
			case float64:
				if v == -12 || v == 100 || v == 5 {
					t.Errorf("field %q holds a coordinate: %v", k, v)
				}
			case string:
				for _, leak := range []string{"coal", "-12,100,5", "-12 100 5", "m12-100-5", "chest-m12"} {
					if strings.Contains(v, leak) {
						t.Errorf("field %q leaks %q: %q", k, leak, v)
					}
				}
			}
		}
	}
	if lines == 0 {
		t.Error("no log lines captured")
	}
}

func TestAuthRoutesOnlyWhenConfigured(t *testing.T) {
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"}]`)
	if err != nil {
		t.Fatal(err)
	}
	poller := telemetry.NewPoller(units, &http.Client{}, time.Second)
	status := func(a *auth.Auth) int {
		h := newHandler(units, poller, nil, a.Operator, logging.New("error"), a.Mount)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
		return rec.Code
	}
	if got := status(auth.Disabled()); got != http.StatusNotFound {
		t.Fatalf("disabled: /auth/me %d, want 404", got)
	}
	on, err := auth.New(auth.Config{Origin: "https://crew.example", DataDir: t.TempDir(), Operators: `[{"id":"owner","name":"Owner"}]`})
	if err != nil {
		t.Fatal(err)
	}
	if got := status(on); got != http.StatusUnauthorized {
		t.Fatalf("enabled: /auth/me %d, want 401", got)
	}
}

func TestStoreDownKeepsConsoleAndStreamUp(t *testing.T) {
	units, _ := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"}]`)
	poller := telemetry.NewPoller(units, &http.Client{}, time.Second)
	a, err := auth.New(auth.Config{Origin: "https://crew.example", DataDir: t.TempDir(), Operators: `[{"id":"owner","name":"Owner"}]`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, poller, nil, a.Operator, logging.New("error"), func(mux *http.ServeMux) {
		api := work.Routes(mux, &work.Lazy{}, units, "tok", poller.PublishWork)
		api.MountOperator(mux, a)
		poller.SetWorkSource(api.Feed)
	})
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200},
		{"POST", "/v1/work/crew-01/stop", 403},
		{"GET", "/v1/work/crew-01", 401},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/units/stream")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestWorkStreamNeedsARealSession(t *testing.T) {
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"}]`)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	sessionKey := []byte("0123456789abcdef0123456789abcdef")
	credentialID := []byte("independent-test-credential")
	passkeys, err := json.Marshal([]auth.Passkey{{
		ID: credentialID, PublicKey: []byte("test-public-key"), UserHandle: []byte("test-user-handle"), Operator: "owner",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "session.key"), sessionKey, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "passkeys.json"), passkeys, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(auth.Config{
		Origin: "https://crew.example.test", DataDir: dataDir, InvitesDir: t.TempDir(),
		Operators: `[{"id":"owner","name":"Owner"}]`, Log: logging.New("error"),
	})
	if err != nil {
		t.Fatal(err)
	}
	keyHash := sha256.Sum256(credentialID)
	now := time.Now()
	payload, err := json.Marshal(struct {
		Op  string `json:"op"`
		Key string `json:"key"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}{"owner", base64.RawURLEncoding.EncodeToString(keyHash[:16]), now.Unix(), now.Add(12 * time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, sessionKey)
	_, _ = mac.Write([]byte(body))
	cookie := &http.Cookie{Name: auth.SessionCookie, Value: body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
	poller := telemetry.NewPoller(units, &http.Client{}, time.Second)
	h := newHandler(units, poller, nil, a.Operator, logging.New("error"), func(mux *http.ServeMux) {
		api := work.Routes(mux, work.NewMemory(), units, "unit-token", poller.PublishWork)
		api.MountOperator(mux, a)
		poller.SetWorkSource(api.Feed)
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	open := func(c *http.Cookie) <-chan string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/units/stream", nil)
		if c != nil {
			req.AddCookie(c)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		out := make(chan string, 16)
		go func() {
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				if n, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
					out <- n
				}
			}
			close(out)
		}()
		return out
	}
	anon, signed := open(nil), open(cookie)
	expect := func(ch <-chan string, want string) bool {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case n := <-ch:
				if n == want {
					return true
				}
			case <-deadline:
				return false
			}
		}
	}
	if !expect(anon, "units") || !expect(signed, "units") {
		t.Fatal("streams did not open")
	}
	if !expect(signed, "work") {
		t.Fatal("signed-in stream missed its history")
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/work/crew-01/stop", strings.NewReader("{}"))
	req.Header.Set("X-Crew-Request", "1")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("enqueue: %d", resp.StatusCode)
	}

	if !expect(signed, "work") {
		t.Fatal("signed-in stream missed the enqueue")
	}
	quiet := time.After(300 * time.Millisecond)
	for {
		select {
		case n := <-anon:
			// The fleet log is public; task bodies and coordinates are not.
			if n == "events" || n == "log" {
				continue
			}
			t.Fatalf("anonymous stream got %q", n)
		case <-quiet:
			return
		}
	}
}

func TestBornEventMapsToHistoryRow(t *testing.T) {
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	b := telemetry.Born{
		Event: telemetry.Event{Unit: "crew-01", At: at, Kind: "task_failed", Level: "crit",
			Text: "failed haul: no path", Task: "11111111-1111-1111-1111-111111111111",
			Template: "haul", Took: 1500 * time.Millisecond},
		Pos: telemetry.Position{X: 1.5, Y: 64, Z: -2, Known: true},
	}
	e, h := bornEvent(b)
	if e.Unit != "crew-01" || !e.At.Equal(at) || e.Kind != "task_failed" || e.Severity != "crit" {
		t.Fatalf("mapped wrong: %+v", e)
	}
	if e.TaskID == nil || e.TaskID.String() != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("task: %v", e.TaskID)
	}
	if e.Pos == nil || *e.Pos != (events.Pos{X: 1.5, Y: 64, Z: -2}) {
		t.Fatalf("pos: %+v", e.Pos)
	}
	if h.Template != "haul" || h.Took != 1500*time.Millisecond || h.Task != b.Task {
		t.Fatalf("hint: %+v", h)
	}
	// The payload holds the text the feed showed, so history reads like the
	// live log did, and the duration in a unit a query can compare.
	var p map[string]json.RawMessage
	if err := json.Unmarshal(e.Payload, &p); err != nil || string(p["text"]) != `"failed haul: no path"` ||
		string(p["template"]) != `"haul"` || string(p["duration_ms"]) != `1500` {
		t.Fatalf("payload: %s (%v)", e.Payload, err)
	}

	// An id the queue would not recognise stays in the payload rather than
	// being lost, and an unknown position stores as none.
	b.Task, b.Pos.Known = "run-local-7", false
	e, h = bornEvent(b)
	if e.TaskID != nil || e.Pos != nil {
		t.Fatalf("unrecognised id or pos stored: %+v", e)
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil || string(p["task"]) != `"run-local-7"` {
		t.Fatalf("payload: %s (%v)", e.Payload, err)
	}
	if h.Task != "run-local-7" {
		t.Fatalf("hint keeps the raw id so a start pairs with its finish: %+v", h)
	}

	// A text with quotes and control characters stays valid JSON.
	b.Text = "failed \"x\"\n\t"
	if e, _ = bornEvent(b); !json.Valid(e.Payload) {
		t.Fatalf("payload is not JSON: %s", e.Payload)
	}
}

func TestBornEventCarriesItsClosedAttributesInThePayload(t *testing.T) {
	b := telemetry.Born{Event: telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "tool_worn", Level: "crit",
		Text: "held worn: critical", Attrs: map[string]any{"slot": "held", "bucket": "critical", "amplifier": 2}}}
	e, _ := bornEvent(b)
	var p map[string]any
	if err := json.Unmarshal(e.Payload, &p); err != nil || p["slot"] != "held" || p["bucket"] != "critical" || p["amplifier"] != float64(2) || p["text"] != "held worn: critical" {
		t.Fatalf("payload: %s (%v)", e.Payload, err)
	}
}

func TestBornEventKeepsItsDayPhaseForTheReplay(t *testing.T) {
	b := telemetry.Born{Event: telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "task_done", Level: "ok", Text: "done", DayPhase: "dusk"}}
	e, _ := bornEvent(b)
	var p map[string]any
	if err := json.Unmarshal(e.Payload, &p); err != nil || p["day_phase"] != "dusk" {
		t.Fatalf("payload: %s (%v)", e.Payload, err)
	}
	b.DayPhase = ""
	e, _ = bornEvent(b)
	p = nil
	if err := json.Unmarshal(e.Payload, &p); err != nil || p["day_phase"] != nil {
		t.Fatalf("an unknown phase was stored: %s (%v)", e.Payload, err)
	}
}

func TestBornEventStoresWorldAndDimensionInThePayloadNotAColumn(t *testing.T) {
	b := telemetry.Born{Event: telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "died", Level: "crit", Text: "died", World: "fwb", Dim: "nether"},
		Pos: telemetry.Position{X: 1, Y: 2, Z: 3, Known: true}}
	e, _ := bornEvent(b)
	var p map[string]any
	if err := json.Unmarshal(e.Payload, &p); err != nil || p["world"] != "fwb" || p["dim"] != "nether" {
		t.Fatalf("payload: %s (%v)", e.Payload, err)
	}
	// The coordinates stay in the position column, never in the payload.
	for _, k := range []string{"x", "y", "z", "pos"} {
		if _, leaked := p[k]; leaked {
			t.Errorf("payload carries %q: %s", k, e.Payload)
		}
	}

	// An older event with neither stays free of both keys.
	b.World, b.Dim = "", ""
	e, _ = bornEvent(b)
	if strings.Contains(string(e.Payload), "world") || strings.Contains(string(e.Payload), `"dim"`) {
		t.Errorf("empty world or dim was written: %s", e.Payload)
	}
}

func TestUnitDetailRouteIsServedBeforeTheProxy(t *testing.T) {
	// If the detail path ever reached the proxy it would be 404d there;
	// the upstream counts to prove it never got that far.
	var upstream atomic.Int32
	unit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.Add(1)
		if r.URL.Path == "/camera" {
			_, _ = fmt.Fprint(w, "unit body")
		}
	}))
	defer unit.Close()
	units, err := roster.Parse(fmt.Sprintf(`[{"id":"crew-01","name":"Agate","url":%q,"player":"-12"}]`, unit.URL))
	if err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	sessionKey := []byte("0123456789abcdef0123456789abcdef")
	credentialID := []byte("independent-test-credential")
	passkeys, err := json.Marshal([]auth.Passkey{{
		ID: credentialID, PublicKey: []byte("test-public-key"), UserHandle: []byte("test-user-handle"), Operator: "owner",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "session.key"), sessionKey, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "passkeys.json"), passkeys, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(auth.Config{
		Origin: "https://crew.example.test", DataDir: dataDir, InvitesDir: t.TempDir(),
		Operators: `[{"id":"owner","name":"Owner"}]`, Log: logging.New("error"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, a.Operator, logging.New("error"))

	// Signed out the route refuses, and it is crew-control's own 401
	// rather than the proxy's 404: the ender chest is private.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/units/crew-01/detail", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d, want 401", rec.Code)
	}
	if n := upstream.Load(); n != 0 {
		t.Fatalf("the upstream saw %d requests, want 0", n)
	}

	cookie := sessionCookie(t, sessionKey, credentialID)
	req := httptest.NewRequest(http.MethodGet, "/units/crew-01/detail", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed in: %d body %q", rec.Code, rec.Body)
	}
	var v struct {
		Save struct {
			State string `json:"state"`
		} `json:"save"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("body is not JSON: %q", rec.Body)
	}
	if v.Save.State != "off" {
		t.Errorf("save state = %q, want off with no source configured", v.Save.State)
	}
	if n := upstream.Load(); n != 0 {
		t.Fatalf("the upstream saw %d requests, want 0", n)
	}

	// A method the route does not have stays the family's 404, and the
	// proxy's allow-list is unchanged.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/units/crew-01/detail", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST detail: %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/units/crew-01/camera", nil))
	if rec.Code != http.StatusOK || upstream.Load() != 1 {
		t.Errorf("camera: %d, want the proxy still serving it", rec.Code)
	}
}

func sessionCookie(t *testing.T, sessionKey, credentialID []byte) *http.Cookie {
	t.Helper()
	keyHash := sha256.Sum256(credentialID)
	now := time.Now()
	payload, err := json.Marshal(struct {
		Op  string `json:"op"`
		Key string `json:"key"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}{"owner", base64.RawURLEncoding.EncodeToString(keyHash[:16]), now.Unix(), now.Add(12 * time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, sessionKey)
	_, _ = mac.Write([]byte(body))
	return &http.Cookie{Name: auth.SessionCookie, Value: body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
}

func TestBornEventKeepsOnlyAPlausibleSessionAndVersion(t *testing.T) {
	b := telemetry.Born{
		Event:   telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "task_failed", Level: "crit"},
		Session: "6a36f7ecb575", Version: "1.79.0",
	}
	if e, _ := bornEvent(b); e.SessionID != "6a36f7ecb575" || e.CrewVersion != "1.79.0" {
		t.Fatalf("session %q version %q", e.SessionID, e.CrewVersion)
	}
	b.Session, b.Version = "not a session\n", "a version with spaces"
	if e, _ := bornEvent(b); e.SessionID != "" || e.CrewVersion != "" {
		t.Fatalf("unusable values stored: %q %q", e.SessionID, e.CrewVersion)
	}
}

func TestUnitEventSinkStoresAKitFailureWithItsSession(t *testing.T) {
	mem := events.NewMemory()
	l := &events.Lazy{}
	l.Set(mem)
	w := events.NewWriter(l, logging.New("error"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	now := time.Date(2026, 11, 2, 3, 0, 0, 0, time.UTC)
	sink := unitEventSink(w, func() time.Time { return now })
	body := `{"kind":"kit_failed","at":"2026-11-02T03:00:00Z","reason_code":"kit_no_path","reason":"no path","session_id":"6a36f7ecb575","crew_version":"1.79.0","future":1}`
	if err := sink("crew-01", []byte(body)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"kind":"task_failed"}`, `{"kind":"kit_failed","session_id":"NOT A SESSION"}`, `not json`} {
		if err := sink("crew-01", []byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	cancel()
	<-done
	page, err := mem.Query(context.Background(), events.Query{Kind: "kit_failed"})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("stored %v, %v", page.Events, err)
	}
	if e := page.Events[0]; e.Unit != "crew-01" || e.ReasonCode != "kit_no_path" || e.SessionID != "6a36f7ecb575" || e.CrewVersion != "1.79.0" {
		t.Fatalf("%+v", e)
	}
}

func TestBornFailureRowCarriesItsAnalyticColumns(t *testing.T) {
	b := telemetry.Born{
		Event: telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "task_failed", Level: "crit",
			Template: "gather_and_deposit", Took: 1500 * time.Millisecond, ReasonCode: "missing_tool"},
		Session: "6a36f7ecb575", Version: "1.79.0",
	}
	e, _ := bornEvent(b)
	if e.ReasonCode != "missing_tool" || e.Outcome != events.OutcomeFailed || e.DurationMS == nil || *e.DurationMS != 1500 ||
		e.SessionID != "6a36f7ecb575" || e.CrewVersion != "1.79.0" {
		t.Fatalf("%+v", e)
	}
}

func TestGatheringBecomesPerClassCountsAndAYieldHeatCellOnlyWhileGatheringInTheOverworld(t *testing.T) {
	ids := []string{"crew-01", "crew-02"}
	fleet := metrics.New(ids)
	hm := heat.New()
	tracker := gather.NewTracker()
	at := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

	items := func(log, stone int) []telemetry.LiveItem {
		return []telemetry.LiveItem{{Slot: 0, Name: "oak_log", Count: log}, {Slot: 1, Name: "cobblestone", Count: stone}}
	}
	lives := map[string]telemetry.Live{}
	step := func(sec int, task string, dim int32, log, stone int) {
		snap := []telemetry.Status{{ID: "crew-01", Task: &telemetry.TaskSummary{Template: task}}, {ID: "crew-02"}}
		pos := []telemetry.Position{{ID: "crew-01", X: 41, Z: -7, Dim: dim, Known: true}, {ID: "crew-02", X: 1, Z: 1, Known: true}}
		lives["crew-01"] = telemetry.Live{ID: "crew-01", Online: true, Inventory: items(log, stone)}
		lives["crew-02"] = telemetry.Live{ID: "crew-02", Online: true, Inventory: items(500, 500)}
		recordGathering(at.Add(time.Duration(sec)*time.Second), ids, tracker, fleet, hm, snap, pos, func(id string) (telemetry.Live, bool) {
			lv, ok := lives[id]
			return lv, ok
		})
	}
	step(0, "gather_and_deposit", 0, 2, 0)
	step(1, "gather_and_deposit", 0, 5, 1)  // 3 wood, 1 stone, in the overworld
	step(2, "withdraw", 0, 5, 41)           // a chest withdrawal: nothing
	step(3, "gather_and_deposit", 0, 5, 41) // and it is not counted later
	step(4, "gather_and_deposit", 1, 6, 41) // 1 wood in the nether: counted, not mapped

	body := scrape(t, fleet)
	for _, want := range []string{
		`crew_fleet_gathered_items_total{class="wood",unit="crew-01",world="crew-lab"} 4`,
		`crew_fleet_gathered_items_total{class="stone",unit="crew-01",world="crew-lab"} 1`,
		`crew_fleet_gathered_items_total{class="wood",unit="crew-02",world="crew-lab"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	g := hm.Query("crew-01", heat.Yield, "15m", at.Add(time.Minute))
	if len(g.Cells) != 1 || g.Cells[0] != [3]int32{10, -2, 4} {
		t.Errorf("yield cells = %v, want the 4 overworld items in the cell around x 41 z -7", g.Cells)
	}
}

func scrape(t *testing.T, f *metrics.Fleet) string {
	t.Helper()
	rec := httptest.NewRecorder()
	f.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func TestExportOfAJobFindsItsEvents(t *testing.T) {
	ctx := context.Background()
	queue := work.NewMemory()
	job, step := uuid.New(), uuid.New()
	item, err := queue.EnqueueStep(ctx, "crew-01", []byte(`{"template":"goto","params":{"x":1,"y":64,"z":1}}`), "scheduler", job, step)
	if err != nil {
		t.Fatal(err)
	}
	store := events.NewMemory()
	lazy := &events.Lazy{}
	lazy.Set(store)
	w := events.NewWriter(lazy, logging.New("error"))
	w.JobOf = jobOf(queue)
	e, h := bornEvent(telemetry.Born{Event: telemetry.Event{Unit: "crew-01", At: time.Now(), Kind: "task_started", Level: "info", Task: item.ID.String()}})
	w.Add(e, h)
	done, cancel := context.WithCancel(ctx)
	cancel()
	w.Run(done)
	page, err := store.Query(ctx, events.Query{JobID: &job})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("events for the job: %d, %v", len(page.Events), err)
	}
}

// A unit that answers but has not spawned is online to the rules and not in
// the world.
func TestTheRulesAreToldWhichUnitsAreInTheWorld(t *testing.T) {
	state := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body)
		}))
	}
	in := state(`{"session_id":"abc","state":{"spawned":true}}`)
	defer in.Close()
	out := state(`{"session_id":"def","state":{"spawned":false}}`)
	defer out.Close()
	units, err := roster.Parse(fmt.Sprintf(
		`[{"id":"crew-01","name":"Agate","url":%q},{"id":"crew-02","name":"Basalt","url":%q}]`, in.URL, out.URL))
	if err != nil {
		t.Fatal(err)
	}
	poller := telemetry.NewPoller(units, &http.Client{}, 100*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go poller.Run(ctx)
	r := insight.NewRunner(events.NewMemory(), insight.NewTracker())
	watchUnits(r, units, poller, nil, nil, logging.New("error"))

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if online := r.Online(); online["crew-01"] && online["crew-02"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("units never polled: %v", r.Online())
		}
	}
	if got := r.InWorld(); len(got) != 1 || got["crew-01"] != "abc" {
		t.Fatalf("in the world = %v, want crew-01 on its connection alone", got)
	}
}

// A unit built before the plan field says nothing of a plan, and the rules
// take that as none.
func TestTheRulesAreToldWhatUnitsSayOfTheirPlans(t *testing.T) {
	state := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body)
		}))
	}
	planned := state(`{"state":{"spawned":true},"plan":{"due":true},"tasks":{"recent":[
		{"id":"a","state":"failed","updated":"2026-12-25T10:00:00Z"},
		{"id":"b","state":"done","updated":"2026-12-25T09:00:00Z"}]}}`)
	defer planned.Close()
	old := state(`{"state":{"spawned":true}}`)
	defer old.Close()
	units, err := roster.Parse(fmt.Sprintf(
		`[{"id":"crew-01","name":"Agate","url":%q},{"id":"crew-02","name":"Basalt","url":%q}]`, planned.URL, old.URL))
	if err != nil {
		t.Fatal(err)
	}
	poller := telemetry.NewPoller(units, &http.Client{}, 100*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go poller.Run(ctx)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if online := onlineUnits(poller); online["crew-01"] && online["crew-02"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("units never polled")
		}
	}
	r := insight.NewRunner(events.NewMemory(), insight.NewTracker())
	watchUnits(r, units, poller,
		func(string) (lifecycle.Record, bool) { return lifecycle.Record{}, false },
		func(context.Context, string) ([]work.Item, error) { return nil, nil }, logging.New("error"))
	got := r.Activity(ctx)
	if u := got["crew-01"]; !u.PlanDue || u.PlanDoneAt.IsZero() {
		t.Errorf("planned unit = %+v", u)
	}
	if u := got["crew-02"]; u.PlanDue || !u.PlanDoneAt.IsZero() {
		t.Errorf("older unit = %+v", u)
	}
}

func TestUnitEventsRecordTheWorldTheyHappenedIn(t *testing.T) {
	mem := events.NewMemory()
	l := &events.Lazy{}
	l.Set(mem)
	w := events.NewWriter(l, logging.New("error"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	sink := unitEventSink(w, time.Now, func(string) (string, bool) { return "test-yard", true })
	if err := sink("crew-01", []byte(`{"kind":"kit_failed","at":"`+time.Now().UTC().Format(time.RFC3339)+`","reason_code":"kit_no_path"}`)); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	page, err := mem.Query(context.Background(), events.Query{Kind: "kit_failed"})
	if err != nil || len(page.Events) != 1 || page.Events[0].World() != "test-yard" {
		t.Fatalf("stored %v, %v", page.Events, err)
	}
}
