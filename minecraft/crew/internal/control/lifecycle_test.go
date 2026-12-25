package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
)

// registrar records what a unit registers and answers each route as told.
type registrar struct {
	mu     sync.Mutex
	got    []string
	hellos []helloBody
	// wasReady is the controller's memory of the unit.
	wasReady bool
	reasons  []string
	codes    map[string][]int
	heads    []string
}

type stubKit struct {
	settled func() bool
	failure func() string
	busy    bool
}

func (k stubKit) KitSettled() bool   { return k.settled() }
func (k stubKit) KitFailure() string { return k.failure() }
func (k stubKit) KitBusy() bool      { return k.busy }

// register runs a client's reporting against a controller that answers each
// leaf with codes in turn, then 200.
func register(t *testing.T, codes map[string][]int, kitted func() bool, failure ...func() string) (*registrar, *Lifecycle, *Client) {
	t.Helper()
	g := &registrar{codes: codes}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/units/"+unit+"/{leaf}", func(w http.ResponseWriter, r *http.Request) {
		var b helloBody
		_ = json.NewDecoder(r.Body).Decode(&b)
		leaf := r.PathValue("leaf")
		g.mu.Lock()
		defer g.mu.Unlock()
		code := http.StatusOK
		if c := g.codes[leaf]; len(c) > 0 {
			code, g.codes[leaf] = c[0], c[1:]
		}
		g.got = append(g.got, leaf+" "+b.Phase)
		if leaf == "hello" {
			g.hellos = append(g.hellos, b)
		}
		g.reasons = append(g.reasons, b.ReasonCode)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]bool{"was_ready": g.wasReady})
	})
	mux.HandleFunc("GET /v1/units/"+unit+"/work", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.heads = append(g.heads, r.Header.Get("X-Crew-Phase")+" "+r.Header.Get("X-Crew-Session"))
		g.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base, _ := url.Parse(srv.URL)
	c := New(base, unit, token, &stubRunner{}, &capLog{})
	l := NewLifecycle(Identity{Name: "Agate", Role: "miner"})
	kit := stubKit{settled: kitted, failure: func() string { return "" }}
	if len(failure) > 0 {
		kit.failure = failure[0]
	}
	c.Report(l, kit)
	c.sleep = func(ctx context.Context, _ time.Duration) bool { return realSleep(ctx, time.Millisecond) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.reportLifecycle(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return g, l, c
}

// settles waits for the posts to be want, and checks that no more follow.
func (g *registrar) settles(t *testing.T, want ...string) {
	t.Helper()
	read := func() []string {
		g.mu.Lock()
		defer g.mu.Unlock()
		return slices.Clone(g.got)
	}
	for deadline := time.Now().Add(5 * time.Second); len(read()) < len(want) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if got := read(); !slices.Equal(got, want) {
		t.Fatalf("posts = %v, want %v", got, want)
	}
}

func TestAUnitSaysHelloOnceThenReportsReady(t *testing.T) {
	session := sessionid.Begin()
	var kitted atomic.Bool
	g, l, c := register(t, nil, kitted.Load)
	g.settles(t)
	l.Spawned(Facts{CrewVersion: "1.2.3", KitRev: "r1", ServerVersion: "1.26", Protocol: 5, UniqueID: -7})
	g.settles(t, "hello kitting")
	if l.PlanAllowed() {
		t.Fatal("the plan started before the kit check")
	}
	kitted.Store(true)
	g.settles(t, "hello kitting", "phase ready")
	if !l.PlanAllowed() {
		t.Fatal("the plan is held after ready")
	}
	h := g.hellos[0]
	if h.SessionID != session || h.Name != "Agate" || h.Server.Protocol != 5 || h.Player.UniqueID != "-7" || h.KitRev != "r1" {
		t.Errorf("hello = %+v", h)
	}
	// Running short of food later does not take it out of service, and a
	// controller that restarted is told again.
	kitted.Store(false)
	c.rehello.Store(true)
	g.settles(t, "hello kitting", "phase ready", "hello ready")
}

func TestAControllerWithoutTheRouteHoldsNothingBack(t *testing.T) {
	sessionid.Begin()
	g, l, _ := register(t, map[string][]int{"hello": {http.StatusNotFound}}, func() bool { return false })
	l.Spawned(Facts{})
	g.settles(t, "hello kitting")
	if !l.PlanAllowed() {
		t.Fatal("the plan waits on a controller that will never answer")
	}
}

func TestAReportIsRetriedAndAForgottenHelloSaidAgain(t *testing.T) {
	sessionid.Begin()
	var kitted atomic.Bool
	g, l, _ := register(t, map[string][]int{"hello": {http.StatusServiceUnavailable}, "phase": {http.StatusConflict}}, kitted.Load)
	l.Spawned(Facts{})
	g.settles(t, "hello kitting", "hello kitting")
	kitted.Store(true)
	g.settles(t, "hello kitting", "hello kitting", "phase ready", "hello ready")
}

func TestThePollCarriesTheHeartbeat(t *testing.T) {
	session := sessionid.Begin()
	g, l, c := register(t, nil, func() bool { return true })
	if _, err := c.poll(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	l.Spawned(Facts{})
	g.settles(t, "hello ready")
	if _, err := c.poll(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	l.Left()
	if _, err := c.poll(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"joining " + session, "ready " + session, "joining " + session}
	if !slices.Equal(g.heads, want) {
		t.Errorf("headers = %q, want %q", g.heads, want)
	}
}

// onClock makes l tell the time from the returned counter of seconds.
func onClock(l *Lifecycle) *atomic.Int64 {
	var clock atomic.Int64
	l.mu.Lock()
	l.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	l.mu.Unlock()
	return &clock
}

func TestAUnitKeptFromItsKitIsReadyAnyway(t *testing.T) {
	sessionid.Begin()
	g, l, _ := register(t, nil, func() bool { return false })
	clock := onClock(l)
	l.Spawned(Facts{ServerVersion: "*"})
	g.settles(t, "hello kitting")
	clock.Store(int64(kitWait / time.Second))
	g.settles(t, "hello kitting", "phase ready")
	if v := g.hellos[0].Server.Version; v != "" {
		t.Errorf("version %q would have the hello refused", v)
	}
}

func TestAFailedKitVisitHoldsOnlyAUnitThatMust(t *testing.T) {
	for name, c := range map[string]struct {
		wasReady, needsKit, works bool
	}{
		"never ready":           {works: false},
		"ready before":          {wasReady: true, works: true},
		"ready before, warrior": {wasReady: true, needsKit: true},
	} {
		sessionid.Begin()
		var broken atomic.Bool
		broken.Store(true)
		g, l, client := register(t, nil, func() bool { return !broken.Load() }, func() string {
			if broken.Load() {
				return "kit_no_path"
			}
			return ""
		})
		g.mu.Lock()
		g.wasReady = c.wasReady
		g.mu.Unlock()
		l.mu.Lock()
		l.id.NeedsKit = c.needsKit
		l.mu.Unlock()
		clock := onClock(l)
		l.Spawned(Facts{})
		g.settles(t, "hello kitting")
		clock.Store(int64(kitWait / time.Second))
		if !c.works {
			g.settles(t, "hello kitting")
			if l.PlanAllowed() {
				t.Errorf("%s: the plan runs", name)
			}
			continue
		}
		g.settles(t, "hello kitting", "phase ready")
		if !l.PlanAllowed() || g.reasons[1] != "kit_no_path" {
			t.Errorf("%s: plan allowed = %v, reasons = %q", name, l.PlanAllowed(), g.reasons)
		}
		if _, err := client.poll(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		// The retried visit succeeds, and the controller is told.
		broken.Store(false)
		g.settles(t, "hello kitting", "phase ready", "phase ready")
		if g.reasons[2] != "" {
			t.Errorf("%s: still degraded: %q", name, g.reasons[2])
		}
	}
}

func TestAProcessRemembersItWasReady(t *testing.T) {
	broken := false
	kit := stubKit{settled: func() bool { return !broken }, failure: func() string {
		if broken {
			return "kit_chest_timeout"
		}
		return ""
	}}
	l := NewLifecycle(Identity{})
	clock := onClock(l)
	l.Spawned(Facts{})
	l.check(kit)
	l.Left()
	broken = true
	l.Spawned(Facts{})
	l.check(kit)
	if l.PlanAllowed() {
		t.Fatal("degraded before the visit had its time")
	}
	clock.Store(int64(kitWait / time.Second))
	l.check(kit)
	if phase, degraded, _ := l.snapshot(); phase != phaseReady || degraded != "kit_chest_timeout" {
		t.Fatalf("%s %q", phase, degraded)
	}
}

func TestAVisitUnderWayIsWaitedFor(t *testing.T) {
	kit := stubKit{settled: func() bool { return false }, failure: func() string { return "" }, busy: true}
	l := NewLifecycle(Identity{NeedsKit: true})
	clock := onClock(l)
	l.Spawned(Facts{})
	clock.Store(int64(kitWait / time.Second))
	l.check(kit)
	if l.PlanAllowed() {
		t.Fatal("ready in the middle of a visit")
	}
}
