// Package proxy exposes an allow-list of each unit's camera routes and
// nothing else, so the public console cannot reach a unit's task or metrics
// endpoints.
package proxy

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/pkg/cameraroutes"
)

// Proxy serves the camera routes and can close a unit's open sockets.
type Proxy struct {
	handler http.Handler
	roster  roster.View

	mu    sync.Mutex
	socks map[string]map[net.Conn]struct{}
	shut  map[string]bool
}

// Handler serves only the allow-listed GET routes under /units/{id}/, where
// {id} is a unit's id or its in-game name.
func Handler(r roster.View, log *logging.Logger) http.Handler {
	return New(r, log)
}

// New is Handler with the sockets it holds reachable, so an offboarded unit
// can have them closed.
func New(r roster.View, log *logging.Logger) *Proxy {
	p := &Proxy{roster: r, socks: map[string]map[net.Conn]struct{}{}, shut: map[string]bool{}}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			unit, ok := r.Resolve(pr.In.PathValue("id"))
			if !ok {
				// The route guard has already checked the unit; if that ever
				// breaks, an empty host makes the transport fail with a 502
				// rather than send the inbound URL anywhere.
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = ""
				return
			}
			pr.SetURL(unit.URL)
			// Strip the /units/{id} prefix, spelled as the caller wrote it; the
			// mux has matched the rest against the allow-list, so it is safe
			// to forward verbatim.
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/units/"+pr.In.PathValue("id"))
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = cameraQuery(pr.In)
			// A unit accepts its camera websocket with the default origin
			// check, which rejects an Origin that differs from Host. The
			// browser's Origin is the console's host, so the unit must see
			// that same Host rather than its own.
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Forwarded-Server", "Forwarded"} {
				pr.Out.Header.Del(h)
			}
			pr.SetXForwarded()
		},
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       60 * time.Second,
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			// A viewer closing its tile cancels the request; that is not an
			// upstream fault.
			if errors.Is(err, context.Canceled) {
				return
			}
			log.Warn("proxy_upstream_failed", logging.Fields{
				"unit":  req.PathValue("id"),
				"error": err.Error(),
			})
			http.Error(w, "unit unavailable", http.StatusBadGateway)
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/units/{id}/camera", guard(r, rp))
	mux.HandleFunc("/units/{id}/v1/state", guard(r, rp))
	for _, f := range cameraroutes.Files {
		mux.HandleFunc("/units/{id}/v1/camera/"+f, guard(r, rp))
	}

	inner := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// ServeMux would answer an unclean path with a redirect to its
		// cleaned form; refuse instead so no spelling of a path is rewritten
		// into a different one.
		if req.URL.Path != path.Clean(req.URL.Path) {
			http.NotFound(w, req)
			return
		}
		mux.ServeHTTP(w, req)
	})
	p.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if id == "" {
			if rest, ok := strings.CutPrefix(req.URL.Path, "/units/"); ok {
				id, _, _ = strings.Cut(rest, "/")
			}
		}
		if u, ok := r.Resolve(id); ok {
			id = u.ID
		}
		if strings.HasSuffix(req.URL.Path, "/v1/camera/ws") && p.closed(id) {
			http.NotFound(w, req)
			return
		}
		inner.ServeHTTP(&trackWriter{ResponseWriter: w, unit: id, p: p}, req)
	})
	return p
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.handler.ServeHTTP(w, r)
}

// Close shuts every camera socket of a unit and refuses new ones until Open.
func (p *Proxy) Close(unit string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.shut[unit] = true
	conns := p.socks[unit]
	delete(p.socks, unit)
	p.mu.Unlock()
	for c := range conns {
		_ = c.Close()
	}
}

// Open lets a unit's camera sockets in again, after it is declared anew.
func (p *Proxy) Open(unit string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	delete(p.shut, unit)
	p.mu.Unlock()
}

func (p *Proxy) closed(unit string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.shut[unit]
}

func (p *Proxy) add(unit string, c net.Conn) {
	p.mu.Lock()
	if p.shut[unit] {
		p.mu.Unlock()
		// Close takes the same lock, and a tracked Close takes it again.
		_ = c.Close()
		return
	}
	if p.socks[unit] == nil {
		p.socks[unit] = map[net.Conn]struct{}{}
	}
	p.socks[unit][c] = struct{}{}
	p.mu.Unlock()
}

func (p *Proxy) drop(unit string, c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.socks[unit]; m != nil {
		delete(m, c)
	}
}

type trackWriter struct {
	http.ResponseWriter
	unit string
	p    *Proxy
}

func (w *trackWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *trackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	c, rw, err := h.Hijack()
	if err != nil {
		return nil, nil, err
	}
	tc := &trackedConn{Conn: c, unit: w.unit, p: w.p}
	w.p.add(w.unit, tc)
	return tc, rw, nil
}

type trackedConn struct {
	net.Conn
	unit string
	p    *Proxy
}

func (c *trackedConn) Close() error {
	c.p.drop(c.unit, c)
	return c.Conn.Close()
}

func guard(r roster.View, next http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		// Method is checked here rather than in the mux pattern, whose
		// mismatch answer is 405 rather than the 404 of any other refusal.
		if _, ok := r.Resolve(req.PathValue("id")); !ok || req.Method != http.MethodGet {
			http.NotFound(w, req)
			return
		}
		next.ServeHTTP(w, req)
	}
}

var (
	radiusPattern  = regexp.MustCompile(`^[0-9]{1,3}$`)
	wirePattern    = regexp.MustCompile(`^[0-9]{1,2}$`)
	qualityPattern = regexp.MustCompile(`^(low|med|high)$`)
)

// cameraQuery forwards only the view radius, the render quality and the wire
// version the page asks for, and only to the websocket: they are the query
// parameters the camera reads, and anything else a visitor supplies must not
// reach a unit. Without the wire version a unit answers every viewer with its
// oldest format, however new the page.
func cameraQuery(in *http.Request) string {
	if !strings.HasSuffix(in.URL.Path, "/v1/camera/ws") {
		return ""
	}
	q := url.Values{}
	if r := in.URL.Query().Get("r"); radiusPattern.MatchString(r) {
		q.Set("r", r)
	}
	if v := in.URL.Query().Get("q"); qualityPattern.MatchString(v) {
		q.Set("q", v)
	}
	if w := in.URL.Query().Get("wire"); wirePattern.MatchString(w) {
		q.Set("wire", w)
	}
	return q.Encode()
}
