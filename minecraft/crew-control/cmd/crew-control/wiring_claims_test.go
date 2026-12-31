package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/metrics"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/replay"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// claimCalls drives the chest routes of a running handler as units do.
type claimCalls struct {
	t     *testing.T
	base  string
	token string
}

func (c claimCalls) post(path, token, body string, with ...func(*http.Request)) (int, http.Header, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, w := range with {
		w(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, http.Header{}, err.Error()
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(out)
}

const oneChest = `"chest":{"x":1,"y":64,"z":1}`

// chest calls one of a unit's chest routes, which must answer and be marked.
func (c claimCalls) chest(unit, leaf, body string) chestclaim.BeginResponse {
	c.t.Helper()
	code, header, out := c.post("/v1/units/"+unit+"/chest/"+leaf, c.token, body)
	if code != http.StatusOK || header.Get("X-Crew-Chests") == "" {
		c.t.Fatalf("%s %s: %d, marked %q: %s", unit, leaf, code, header.Get("X-Crew-Chests"), out)
	}
	var got chestclaim.BeginResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		c.t.Fatal(err)
	}
	return got
}

// claim has unit store coal and protect all of it.
func (c claimCalls) claim(unit string) {
	c.t.Helper()
	g := c.chest(unit, "begin", "{"+oneChest+"}")
	c.chest(unit, "end", "{"+oneChest+`,"visit":"`+g.Visit+`","found":{},"stored":{"coal":4},"keep":{"coal":4}}`)
}

// floor is the coal unit is told to leave, giving the chest back untouched.
func (c claimCalls) floor(unit string) int {
	c.t.Helper()
	g := c.chest(unit, "begin", "{"+oneChest+"}")
	c.chest(unit, "end", "{"+oneChest+`,"visit":"`+g.Visit+`","keep":{}}`)
	return g.Floor["coal"]
}

// hello says what unit can do, waiting out a controller not yet ready for one.
func (c claimCalls) hello(unit, name, capabilities string) {
	c.t.Helper()
	body := `{"name":"` + name + `","session_id":"0123456789abcdef","phase":"ready","capabilities":` + capabilities + `}`
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, _, out := c.post("/v1/units/"+unit+"/hello", c.token, body)
		if code == http.StatusOK {
			return
		}
		if code != http.StatusServiceUnavailable || time.Now().After(deadline) {
			c.t.Fatalf("hello: %d %s", code, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// claimRig is the whole handler, built as main builds it, with a claim store.
func claimRig(t *testing.T) (*rig, claimCalls) {
	t.Helper()
	g := wiringRig(t)
	g.wiring.claims = &claimStore{}
	g.wiring.claims.set(chestclaim.NewMemory())
	h, _ := g.handler()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return g, claimCalls{t: t, base: srv.URL, token: "unit-token"}
}

func TestTheHandlerServesTheChestRoutes(t *testing.T) {
	_, c := claimRig(t)
	c.claim("crew-01")
	if got := c.floor("crew-02"); got != 4 {
		t.Fatalf("floor = %d, want 4", got)
	}
}

func TestAHelloWithoutSharedChestsDropsTheUnitsClaims(t *testing.T) {
	_, c := claimRig(t)
	c.claim("crew-01")
	c.hello("crew-01", "Agate", `["deposit","shared_chests"]`)
	if got := c.floor("crew-02"); got != 4 {
		t.Fatalf("floor after a sharing hello = %d, want 4", got)
	}
	c.hello("crew-01", "Agate", `["deposit"]`)
	if got := c.floor("crew-02"); got != 0 {
		t.Fatalf("floor after a hello without it = %d, want 0", got)
	}
}

// The sweep of anonymous reads sends only GET, so the chest routes, found in
// the router as it finds routes, are asked here as a stranger would ask them.
func TestTheChestRoutesStayClosedToAnonymousReaders(t *testing.T) {
	g, c := claimRig(t)
	g.redeclare(registry.VisibilityOperators)
	if code, body := g.read(c.base, "/auth/me", true); code != http.StatusOK {
		t.Fatalf("the operator is not signed in: %d %s", code, body)
	}
	signedIn := func(r *http.Request) { r.AddCookie(g.cookie) }
	var routes []string
	_, patterns := g.handler()
	for _, p := range patterns {
		if _, path, ok := strings.Cut(p, " "); ok && strings.Contains(path, "/chest/") {
			routes = append(routes, path)
		}
	}
	if len(routes) != 3 {
		t.Fatalf("the router has chest routes %v, want three", routes)
	}
	c.claim("crew-04")
	for _, route := range routes {
		for _, id := range []string{"crew-04", "crew-01", "crew-09"} {
			path := strings.Replace(route, "{id}", id, 1)
			for name, ask := range map[string]func() (int, string){
				"GET": func() (int, string) { return g.read(c.base, path, false) },
				"POST": func() (int, string) {
					code, _, out := c.post(path, "", "{"+oneChest+"}")
					return code, out
				},
				"signed-in operator GET": func() (int, string) { return g.read(c.base, path, true) },
				"signed-in operator POST": func() (int, string) {
					code, _, out := c.post(path, "", "{"+oneChest+"}", signedIn)
					return code, out
				},
			} {
				code, body := ask()
				if code < 400 {
					t.Errorf("%s %s = %d", name, path, code)
				}
				for _, mark := range privateMarks {
					if strings.Contains(body, mark) && !strings.Contains(path, mark) {
						t.Errorf("%s %s shows %s", name, path, mark)
					}
				}
			}
			if code, _, _ := c.post(path, "", "{"+oneChest+"}"); code != http.StatusUnauthorized {
				t.Errorf("POST %s with no token = %d, want 401", path, code)
			}
		}
	}
}

const runMain = "CREW_TEST_RUN_MAIN"

// TestMainProcess is the program itself when a test runs this binary as it.
func TestMainProcess(*testing.T) {
	if os.Getenv(runMain) == "1" {
		main()
	}
}

// Some of the wiring is in main alone, which only running it can show.
func TestTheProgramProtectsAndTendsClaims(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainProcess$")
	cmd.Env = []string{runMain + "=1", "LISTEN_ADDR=" + addr, "WORK_STORE=memory", "WORK_TOKEN=unit-token",
		"DATA_DIR=" + t.TempDir(), "LOG_LEVEL=error",
		`CREW_UNITS=[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"},{"id":"crew-02","name":"Basalt","url":"http://127.0.0.1:1"}]`}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	c := claimCalls{t: t, base: "http://" + addr, token: "unit-token"}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if code, _, _ := c.post("/v1/units/crew-01/chest/begin", c.token, "{}"); code == http.StatusBadRequest {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the program never served the chest routes with a store")
		}
	}

	c.claim("crew-01")
	if got := c.floor("crew-02"); got != 4 {
		t.Fatalf("floor = %d, want 4", got)
	}
	c.hello("crew-01", "Agate", `["deposit"]`)
	if got := c.floor("crew-02"); got != 0 {
		t.Fatalf("floor = %d, want 0", got)
	}
	// Sharing again brings nothing back once the claim has been tended away.
	time.Sleep(claimsEvery + 2*time.Second)
	c.hello("crew-01", "Agate", `["deposit","shared_chests"]`)
	if got := c.floor("crew-02"); got != 0 {
		t.Fatalf("floor = %d: the dropped claim was never removed", got)
	}
}

// The same without a database: a pool connects only when it is first asked
// something.
func TestAPostgresPoolBecomesTheClaimStore(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://crew:crew@127.0.0.1:1/crew")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// Already ended, so that what the pool starts stops at once.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	log := logging.New("error")
	units, err := registry.Open("", `[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"}]`, log)
	if err != nil {
		t.Fatal(err)
	}
	claims := &claimStore{}
	usePostgres(ctx, units, alertsFor(units, alerts.Config{}, time.Now()), claims,
		replay.NewFallback(log), &atomic.Pointer[pgxpool.Pool]{}, metrics.New(nil).PruneFinished, log)(pool)
	if _, ok := claims.get().(*ledger.PostgresClaims); !ok {
		t.Fatalf("claim store = %T, want the Postgres one", claims.get())
	}
	// Persist writes once more on the way out, on a context that is not
	// cancelled, so Close must wait until that attempt has left the pool.
	deadline := time.Now().Add(10 * time.Second)
	for pool.Stat().AcquiredConns() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the pool was still in use after the hook returned")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The Postgres path sets the claim store in onPool; without that the chest
// routes stay unanswered once the database is up.
func TestTheProgramWiresPostgresClaims(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	host, port, db, user, pass := pgEnvFromDSN(t, dsn)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainProcess$")
	cmd.Env = []string{runMain + "=1", "LISTEN_ADDR=" + addr, "WORK_TOKEN=unit-token",
		"DATA_DIR=" + t.TempDir(), "LOG_LEVEL=error",
		"PG_HOST=" + host, "PG_PORT=" + port, "PG_DATABASE=" + db, "PG_USERNAME=" + user, "PG_PASSWORD=" + pass,
		`CREW_UNITS=[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"},{"id":"crew-02","name":"Basalt","url":"http://127.0.0.1:1"}]`}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	c := claimCalls{t: t, base: "http://" + addr, token: "unit-token"}
	// An empty body is refused before the store is looked at, so wait on a
	// real visit: the database comes up after the listener.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if code, _, _ := c.post("/v1/units/crew-01/chest/begin", c.token, "{"+oneChest+"}"); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the program never served the chest routes with a Postgres claim store")
		}
	}
	c.claim("crew-01")
	if got := c.floor("crew-02"); got != 4 {
		t.Fatalf("floor = %d, want 4", got)
	}
}

func pgEnvFromDSN(t *testing.T, dsn string) (host, port, db, user, pass string) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	host = u.Hostname()
	port = u.Port()
	if port == "" {
		port = "5432"
	}
	db = strings.TrimPrefix(u.Path, "/")
	user = u.User.Username()
	pass, _ = u.User.Password()
	return host, port, db, user, pass
}
