package main

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	consolepkg "github.com/jdwillmsen/gameops/minecraft/crew-control/internal/console"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
)

const testBodyTimeout = 300 * time.Millisecond

// limited serves newHandler with a short body limit over a real connection,
// which is the only kind that has a deadline, run the way main runs it.
func limited(t *testing.T, unitURL string, mounts ...func(*http.ServeMux)) string {
	t.Helper()
	before := bodyTimeout
	bodyTimeout = testBodyTimeout
	t.Cleanup(func() { bodyTimeout = before })
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"` + unitURL + `"}]`)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(units, telemetry.NewPoller(units, &http.Client{}, time.Second), nil, auth.Disabled().Operator, logging.New("error"), mounts...)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = serve(srv, ln) }()
	return "http://" + ln.Addr().String()
}

func dial(t *testing.T, url string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, bufio.NewReader(conn)
}

func send(t *testing.T, w io.Writer, s string) {
	t.Helper()
	if _, err := io.WriteString(w, s); err != nil {
		t.Fatal(err)
	}
}

// stall sends a request's headers and one byte of its body, and reports whether
// the server hung up within wait.
func stall(t *testing.T, url, method, target, headers string, wait time.Duration) bool {
	t.Helper()
	conn, in := dial(t, url)
	send(t, conn, method+" "+target+" HTTP/1.1\r\nHost: crew.example\r\nContent-Length: 100\r\n"+headers+"\r\n{")
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	_, err := io.Copy(io.Discard, in)
	if e, ok := err.(net.Error); ok && e.Timeout() {
		return false
	}
	return true
}

var methodPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE) /\S*$`)

// routes reads every pattern registered on a mux from the source, so that a
// route added later is tested without anyone listing it. The value says whether
// it is registered behind a unit's token.
func routes(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	packages := map[string][]*ast.File{}
	for _, root := range []string{".", "../../internal", "../../../internal/squad"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			// The proxy has a mux of its own, under /units/.
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.Base(filepath.Dir(p)) == "proxy" {
				return err
			}
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err == nil {
				packages[filepath.Dir(p)] = append(packages[filepath.Dir(p)], f)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	found := map[string]bool{}
	for _, files := range packages {
		consts := map[string]ast.Expr{}
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				if v, ok := n.(*ast.ValueSpec); ok && len(v.Names) == len(v.Values) {
					for i, name := range v.Names {
						consts[name.Name] = v.Values[i]
					}
				}
				return true
			})
		}
		var value func(ast.Expr) (string, bool)
		value = func(e ast.Expr) (string, bool) {
			switch e := e.(type) {
			case *ast.BasicLit:
				s, err := strconv.Unquote(e.Value)
				return s, err == nil
			case *ast.BinaryExpr:
				x, okx := value(e.X)
				y, oky := value(e.Y)
				return x + y, okx && oky
			case *ast.SelectorExpr:
				m, ok := strings.CutPrefix(e.Sel.Name, "Method")
				return strings.ToUpper(m), ok
			case *ast.Ident:
				if c, ok := consts[e.Name]; ok {
					return value(c)
				}
			}
			return "", false
		}
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				// A helper that registers for its callers is handed the
				// pattern, so it is read where it is written.
				if lit, ok := n.(*ast.BasicLit); ok {
					if s, ok := value(lit); ok && methodPattern.MatchString(s) {
						found[s] = found[s] || false
					}
				}
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !slices.Contains([]string{"Handle", "HandleFunc", "HandleUnit", "HandleUnitMarked"}, sel.Sel.Name) {
					return true
				}
				pattern, ok := value(call.Args[0])
				if !ok {
					if id, isName := call.Args[0].(*ast.Ident); isName && id.Obj != nil {
						if _, param := id.Obj.Decl.(*ast.Field); param {
							return true
						}
					}
					t.Fatalf("%s: this test cannot read the pattern", fset.Position(call.Pos()))
				}
				unit := sel.Sel.Name == "HandleUnit" || sel.Sel.Name == "HandleUnitMarked"
				if guard, ok := call.Args[1].(*ast.CallExpr); ok {
					if s, ok := guard.Fun.(*ast.SelectorExpr); ok {
						unit = unit || slices.Contains([]string{"guard", "reading", "training"}, s.Sel.Name)
					}
				}
				found[pattern] = found[pattern] || unit
				return true
			})
		}
	}
	if len(found) < 50 {
		t.Fatalf("found only %d routes", len(found))
	}
	return found
}

// concrete is a request that pattern matches.
func concrete(pattern string) (method, path string) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		method, path = http.MethodPost, pattern
	}
	return method, strings.NewReplacer("{$}", "", "{id}", "crew-01", "{unit}", "crew-01", "{rule}", "a", "{file}", "a").Replace(path)
}

func TestEveryRouteButAUnitsCutsAStalledBody(t *testing.T) {
	all := routes(t)
	// newHandler registers these itself, and would panic on a second time.
	own := map[string]bool{"GET /v1/units/stream": true, "/healthz": true}
	console := http.NewServeMux()
	consolepkg.Mount(console)
	stubs := func(mux *http.ServeMux) {
		for pattern := range all {
			method, p := concrete(pattern)
			if _, registered := console.Handler(httptest.NewRequest(method, p, nil)); registered != pattern && !own[pattern] {
				mux.HandleFunc(pattern, func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) })
			}
		}
	}
	var url string
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("newHandler could not register a route after this test had: "+
					"if newHandler gained a route of its own, add its pattern to own above\n%v", p)
			}
		}()
		url = limited(t, "http://127.0.0.1:1", stubs)
	}()
	// The proxy and the detail route are not on the mux.
	// Nor is OPTIONS *, which names no route.
	targets := map[string]bool{"POST /units/crew-01/camera": false, "GET /units/crew-01/detail": false, "POST /nowhere": false, "OPTIONS *": false}
	maps.Copy(targets, all)
	for pattern, unit := range targets {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			method, p := concrete(pattern)
			wait := 20 * testBodyTimeout
			if unit {
				wait = 3 * testBodyTimeout
			}
			if closed := stall(t, url, method, p, "", wait); closed == unit {
				t.Fatalf("%s %s: hung up %v, a unit's route %v", method, p, closed, unit)
			}
		})
	}
}

func TestUnitRoutesAreThoseBehindAUnitToken(t *testing.T) {
	var want []string
	for pattern, unit := range routes(t) {
		if unit {
			want = append(want, pattern)
		}
	}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(untimedRoutes)); !slices.Equal(got, want) {
		t.Fatalf("untimedRoutes is\n%q\nthe source guards\n%q", got, want)
	}
}

func unitMounts(t *testing.T) func(*http.ServeMux) {
	t.Helper()
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1","squad":"a"}]`)
	if err != nil {
		t.Fatal(err)
	}
	return func(mux *http.ServeMux) {
		api := work.Routes(mux, work.NewMemory(), units, "token", nil)
		life := lifecycle.New(func(lifecycle.Change) {})
		life.Restore(nil, time.Now())
		life.Tick(time.Now(), []lifecycle.Unit{{ID: "crew-01", Name: "Agate"}}, true, nil)
		(&lifecycle.UnitAPI{Tracker: life, Declared: func(string) (lifecycle.Declaration, bool) {
			return lifecycle.Declaration{}, true
		}}).Mount(api)
		squad.Routes(mux, squad.NewStore(), units, "token")
	}
}

func TestAUnitsSlowReportIsNotCut(t *testing.T) {
	url := limited(t, "http://127.0.0.1:1", unitMounts(t))
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/v1/units/crew-01/unit-events", `{}`, http.StatusNoContent},
		{"/v1/units/crew-01/hello", `{"session_id":"0a1b2c3d","phase":"joining","name":"Agate"}`, http.StatusOK},
		{"/v1/squads/a/status", `{"unit":"crew-01"}`, http.StatusNoContent},
	} {
		t.Run(c.path, func(t *testing.T) {
			conn, in := dial(t, url)
			send(t, conn, "POST "+c.path+" HTTP/1.1\r\nHost: crew\r\nAuthorization: Bearer token\r\n"+
				"Content-Length: "+strconv.Itoa(len(c.body))+"\r\n\r\n"+c.body[:1])
			time.Sleep(3 * testBodyTimeout)
			send(t, conn, c.body[1:])
			res, err := http.ReadResponse(in, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != c.want {
				out, _ := io.ReadAll(res.Body)
				t.Fatalf("status %d %q, want %d", res.StatusCode, out, c.want)
			}
		})
	}
}

func TestAUnitRouteCutsWhatNoUnitSends(t *testing.T) {
	url := limited(t, "http://127.0.0.1:1", unitMounts(t))
	const path = "/v1/units/crew-01/events"
	for name, c := range map[string]struct{ target, headers string }{
		"through the ingress": {path, "X-Forwarded-For: 203.0.113.9\r\n"},
		"an unclean path":     {"/v1/units/crew-01/./events", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if !stall(t, url, http.MethodPost, c.target, c.headers, 20*testBodyTimeout) {
				t.Fatal("the connection was left open")
			}
		})
	}
}

func TestALongReadOutlivesTheBodyLimit(t *testing.T) {
	url := limited(t, "http://127.0.0.1:1")
	conn, in := dial(t, url)
	// After a request with a body on the same connection, which must leave no
	// deadline behind.
	send(t, conn, "POST /healthz HTTP/1.1\r\nHost: crew\r\nContent-Length: 2\r\n\r\n{}")
	res, err := http.ReadResponse(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	send(t, conn, "GET /v1/units/stream HTTP/1.1\r\nHost: crew\r\n\r\n")
	res, err = http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * testBodyTimeout))
	_, err = io.Copy(io.Discard, res.Body)
	if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatalf("the stream ended: %v", err)
	}
}

func TestAWebSocketOutlivesTheBodyLimit(t *testing.T) {
	unit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString(line)
		_ = rw.Flush()
	}))
	t.Cleanup(unit.Close)
	conn, in := dial(t, limited(t, unit.URL))
	send(t, conn, "GET /units/crew-01/camera HTTP/1.1\r\nHost: crew\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("no upgrade: %v", err)
	}
	time.Sleep(3 * testBodyTimeout)
	send(t, conn, "still here\n")
	_ = conn.SetReadDeadline(time.Now().Add(20 * testBodyTimeout))
	if got, err := in.ReadString('\n'); got != "still here\n" {
		t.Fatalf("the socket was cut: %q %v", got, err)
	}
}
