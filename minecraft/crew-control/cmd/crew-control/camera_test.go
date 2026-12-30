package main

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/proxy"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

// A camera socket outlives the check that let it in.
func TestAHiddenCameraConnectionIsClosed(t *testing.T) {
	unit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		for buf.Flush() == nil {
			time.Sleep(10 * time.Millisecond)
			_, _ = buf.WriteString("frame\n")
		}
	}))
	defer unit.Close()
	u, _ := url.Parse(unit.URL)
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"` + u.String() + `","world":"beta"}]`)
	if err != nil {
		t.Fatal(err)
	}
	// The same check covers a world turned private and an operator who signed
	// out of one that already is.
	for name, c := range map[string]struct {
		private, signed, later func(*atomic.Bool, *atomic.Bool)
	}{
		"world turns private": {later: func(private, _ *atomic.Bool) { private.Store(true) }},
		"operator signs out": {
			private: func(private, _ *atomic.Bool) { private.Store(true) },
			signed:  func(_, signed *atomic.Bool) { signed.Store(true) },
			later:   func(_, signed *atomic.Bool) { signed.Store(false) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			var private, signed atomic.Bool
			if c.private != nil {
				c.private(&private, &signed)
				c.signed(&private, &signed)
			}
			view := (&scope.Source{
				Worlds:    func() []scope.World { return []scope.World{{ID: "beta", Private: private.Load()}} },
				UnitWorld: func(string) (string, bool) { return "beta", true },
				Signed:    func(*http.Request) bool { return signed.Load() },
			}).Of
			old := recheckEvery
			recheckEvery = 20 * time.Millisecond
			defer func() { recheckEvery = old }()
			srv := httptest.NewServer(hideUnits(proxy.Handler(units, logging.New("error")), units, view))
			defer srv.Close()
			conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("GET /units/crew-01/v1/camera/ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			r := bufio.NewReader(conn)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					t.Fatalf("no frame: %v", err)
				}
				if line == "frame\n" {
					break
				}
			}
			c.later(&private, &signed)
			for {
				if _, err := r.ReadString('\n'); err != nil {
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						t.Fatal("still receiving frames 3s after the unit was hidden")
					}
					return
				}
			}
		})
	}
}
