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
	codes  map[string][]int
	heads  []string
}

type stubKit struct{ settled, failed func() bool }

func (k stubKit) KitSettled() bool { return k.settled() }
func (k stubKit) KitFailed() bool  { return k.failed() }

// register runs a client's reporting against a controller that answers each
// leaf with codes in turn, then 200.
func register(t *testing.T, codes map[string][]int, kitted func() bool, failed ...func() bool) (*registrar, *Lifecycle, *Client) {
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
		w.WriteHeader(code)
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
	kit := stubKit{settled: kitted, failed: func() bool { return false }}
	if len(failed) > 0 {
		kit.failed = failed[0]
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

func TestAUnitKeptFromItsKitIsReadyAnyway(t *testing.T) {
	never := func() bool { return false }
	for name, failed := range map[string]bool{"busy": false, "failed visit": true} {
		sessionid.Begin()
		var clock atomic.Int64
		g, l, _ := register(t, nil, never, func() bool { return failed })
		l.mu.Lock()
		l.now = func() time.Time { return time.Unix(clock.Load(), 0) }
		l.mu.Unlock()
		l.Spawned(Facts{ServerVersion: "*"})
		g.settles(t, "hello kitting")
		clock.Store(int64(kitWait / time.Second))
		if failed {
			g.settles(t, "hello kitting")
		} else {
			g.settles(t, "hello kitting", "phase ready")
		}
		if v := g.hellos[0].Server.Version; v != "" {
			t.Errorf("%s: version %q would have the hello refused", name, v)
		}
	}
}
