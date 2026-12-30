package capacity

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/anon"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

const (
	defaultWindow = time.Hour
	minWindow     = time.Minute
	maxWindow     = 24 * time.Hour
	pageSize      = 200
	maxPages      = 100
)

// API serves GET /v1/capacity. The report holds counts and durations per
// template name, no position, so it is public like the fleet totals. Each
// request scans the event log, so anonymous callers get a one-hour cap and a
// short shared cache; signed-in operators get the full 24 h, uncached.
type API struct {
	// Scope leaves out the work of units a request may not see.
	Scope scope.Func

	store events.Store
	now   func() time.Time
	gate  anon.Gate
	cache *anon.Cache
}

func NewAPI(s events.Store) *API {
	return &API{store: s, now: time.Now, cache: anon.NewCache()}
}

func (a *API) Mount(mux *http.ServeMux, g anon.Gate) {
	a.gate = g
	mux.HandleFunc("GET /v1/capacity", a.get)
}

func span(d time.Duration) string {
	if d >= 24*time.Hour {
		return "24h"
	}
	return "1h"
}

func failReply(status int, msg string) anon.Reply {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return anon.Reply{Status: status, Body: b}
}

func (a *API) get(w http.ResponseWriter, r *http.Request) {
	signed := anon.Signed(a.gate, r)
	limit := maxWindow
	if !signed {
		limit = anon.MaxWindow
	}
	win := defaultWindow
	if s := r.URL.Query().Get("window"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < minWindow || d > limit {
			anon.Write(w, failReply(http.StatusBadRequest, "window must be a duration between 1m and "+span(limit)))
			return
		}
		win = d
	}
	if !signed {
		// Whole minutes, so window=61s and window=62s share one cache entry.
		win = win.Truncate(minWindow)
	}
	scan := func() (anon.Reply, bool) { return a.scan(r, win) }
	if signed {
		rep, _ := scan()
		anon.Write(w, rep)
		return
	}
	anon.Write(w, a.cache.Do(win.String()+"|"+a.Scope.Of(r).Asked(), scan))
}

// scan reads the window's completions and failures. The second result says
// the answer may be kept for other callers.
func (a *API) scan(r *http.Request, win time.Duration) (anon.Reply, bool) {
	to := a.now()
	from := to.Add(-win)
	var es []unitlog.Event
	truncated := false
	for _, kind := range []string{unitlog.KindTaskDone, unitlog.KindTaskFailed, events.KindTaskRollup, events.KindIdleRollup} {
		q := events.Query{Kind: kind, Since: from, Until: to, Limit: pageSize}
		evs, cut, err := events.Scan(r.Context(), a.store, q, maxPages)
		if err != nil {
			return failReply(http.StatusServiceUnavailable, "event store unavailable"), false
		}
		truncated = truncated || cut
		if s := a.Scope.Of(r); !s.All() {
			evs = slices.DeleteFunc(evs, func(e events.Event) bool { return !s.Row(e.Unit, e.World()) })
		}
		es = append(es, unitlog.FromAll(evs)...)
	}
	rep := Compute(from, to, es)
	rep.Truncated = truncated
	b, err := json.Marshal(rep)
	if err != nil {
		return failReply(http.StatusInternalServerError, "encode failed"), false
	}
	return anon.Reply{Status: http.StatusOK, Body: b}, true
}
