package explorer

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

const (
	// A tail polls this often, so a new event reaches a viewer within about
	// a second of being written, inside the two-second target.
	tailEvery = time.Second
	keepAlive = 15 * time.Second
	maxTails  = 16
	// Leaves room for other operators whatever one of them opens.
	maxTailsPerOperator = 4
	tailWriteTimeout    = 5 * time.Second
	// A burst larger than this is cut into the next push.
	tailBatch = 200
	// The furthest behind the newest id a tail may start: 25 pushes. A client
	// further behind reads the history again rather than the table.
	maxBacklog = 5000
	maxBody    = 4 << 10
)

// API serves the explorer to signed-in operators. Events carry unit
// coordinates, so nothing here is reachable signed out.
type API struct {
	// Units answers unit-names, which is 503 while this is unset.
	Units Units
	// Scope narrows rows to the worlds in view.
	Scope scope.Func

	src   Source
	views ViewStore
	gate  events.Gate
	now   func() time.Time
	every time.Duration

	mu sync.Mutex
	// Open tails by operator id.
	tails map[string]int
}

func NewAPI(src Source, views ViewStore, gate events.Gate) *API {
	return &API{src: src, views: views, gate: gate, now: time.Now, every: tailEvery, tails: map[string]int{}}
}

// Mount registers the explorer routes.
func (a *API) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/explorer/events", a.operator(a.query))
	mux.HandleFunc("GET /v1/explorer/tail", a.operator(a.tail))
	mux.HandleFunc("GET /v1/explorer/views", a.operator(a.listViews))
	mux.HandleFunc("GET /v1/explorer/unit-names", a.operator(a.unitNames))
	mux.Handle("POST /v1/explorer/views", a.gate.Require(http.HandlerFunc(a.saveView)))
	mux.Handle("POST /v1/explorer/views/delete", a.gate.Require(http.HandlerFunc(a.deleteView)))
}

func (a *API) operator(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.gate.Operator(r); !ok {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		h(w, r)
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

type view struct {
	ID       int64           `json:"id"`
	Unit     string          `json:"unit"`
	At       time.Time       `json:"at"`
	Kind     string          `json:"kind"`
	Severity string          `json:"severity"`
	World    string          `json:"world,omitempty"`
	Task     string          `json:"task,omitempty"`
	Job      string          `json:"job,omitempty"`
	Pos      *events.Pos     `json:"pos,omitempty"`
	Payload  json.RawMessage `json:"payload"`
}

func viewOf(e events.Event) view {
	v := view{ID: e.ID, Unit: e.Unit, At: e.At, Kind: e.Kind, Severity: e.Severity, Pos: e.Pos, Payload: e.Payload}
	if e.TaskID != nil {
		v.Task = e.TaskID.String()
	}
	if e.JobID != nil {
		v.Job = e.JobID.String()
	}
	if len(v.Payload) == 0 {
		v.Payload = json.RawMessage("{}")
	}
	return v
}

func views(es []events.Event) []view {
	out := make([]view, len(es))
	for i, e := range es {
		out[i] = viewOf(e)
	}
	return out
}

func storeFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil:
	case errors.Is(err, events.ErrUnavailable):
		fail(w, http.StatusServiceUnavailable, "event store unavailable")
	default:
		fail(w, http.StatusInternalServerError, "event store error")
	}
}

func (a *API) query(w http.ResponseWriter, r *http.Request) {
	p, err := ParseParams(r.URL.Query())
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	now := a.now()
	win := Window{Since: p.Filter.Since, Until: p.Filter.Until}
	if win.Since.IsZero() && p.Filter.Range > 0 {
		win.Since = now.Add(-p.Filter.Range)
	}
	// Read before the load, so what is stored in between is sent again by the
	// tail rather than missed. Left out when unknown: the tail then starts
	// from now.
	var head *int64
	if id, err := a.src.LastID(r.Context()); err == nil {
		head = &id
	}
	loaded, err := a.src.Load(r.Context(), win)
	if err != nil {
		storeFail(w, r, err)
		return
	}
	res, err := Run(a.narrow(r, loaded.Events, p.Filter), p.Filter, p.Sort, p.Cursor, p.Limit, now)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	out := struct {
		Events    []view `json:"events"`
		Total     int    `json:"total"`
		Next      string `json:"next,omitempty"`
		Head      *int64 `json:"head,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	}{a.rows(r, res.Events), res.Total, res.Next, head, loaded.Truncated}
	reply(w, http.StatusOK, out)
}

// acquireTail takes a slot for the operator, or says why there is none.
func (a *API) acquireTail(op string) (release func(), status int, why string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	open := 0
	for _, n := range a.tails {
		open += n
	}
	switch {
	case a.tails[op] >= maxTailsPerOperator:
		return nil, http.StatusTooManyRequests, "too many tails for one operator"
	case open >= maxTails:
		return nil, http.StatusServiceUnavailable, "too many tails"
	}
	a.tails[op]++
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.tails[op]--; a.tails[op] == 0 {
			delete(a.tails, op)
		}
	}, 0, ""
}

// tail streams events stored after the head the client last saw, narrowed by
// the same filter. It polls the source rather than hooking the writer, so it
// works unchanged over any store. The session is checked again on every
// poll, because a stream outlives the request check that let it in: it must
// end when the operator signs out, lapses or is removed.
func (a *API) tail(w http.ResponseWriter, r *http.Request) {
	p, err := ParseParams(r.URL.Query())
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var at events.Mark
	s := r.URL.Query().Get("after")
	if s != "" {
		// A held id here would hide everything the database stores.
		if at.ID, err = strconv.ParseInt(s, 10, 64); err != nil || at.ID < 0 || events.Held(at.ID) {
			fail(w, http.StatusBadRequest, "bad after")
			return
		}
	}
	if _, ok := w.(http.Flusher); !ok {
		fail(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	op, _ := a.gate.Operator(r)
	release, status, why := a.acquireTail(op.ID)
	if release == nil {
		fail(w, status, why)
		return
	}
	defer release()

	// Where to start is settled against the newest id, asked again each tick
	// while the store cannot say: with no head from the client it is what is
	// stored now, and never more than maxBacklog behind that.
	placed, gap := false, false
	start := func() {
		if placed {
			return
		}
		last, err := a.src.LastID(r.Context())
		if err != nil {
			return
		}
		switch {
		case s == "":
			at.ID = last
		case last-at.ID > maxBacklog:
			at.ID, gap = last-maxBacklog, true
		}
		placed = true
	}
	start()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// The deadline frees the slot of a client that stopped reading instead of
	// letting it hold the handler forever, past sign-out and shutdown.
	rc := http.NewResponseController(w)
	send := func(b []byte) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(tailWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := w.Write(b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send([]byte(": tail\n\n")) {
		return
	}

	tick := time.NewTicker(a.every)
	defer tick.Stop()
	quiet := time.NewTimer(keepAlive)
	defer quiet.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-quiet.C:
			if !send([]byte(": keep-alive\n\n")) {
				return
			}
			quiet.Reset(keepAlive)
		case <-tick.C:
			if _, ok := a.gate.Operator(r); !ok {
				return
			}
			start()
			from := at
			if !placed {
				// Nothing in the database is wanted yet, only what is held
				// while it cannot say where it is.
				from.ID = math.MaxInt64
			}
			batch, next, err := a.fresh(r.Context(), p.Filter, from)
			if err != nil {
				// A store hiccup is retried on the next tick; the stream
				// stays open so the viewer does not flap.
				continue
			}
			if !placed {
				next.ID = at.ID
			}
			// The head moves past rows the filter dropped, and the client is
			// told, so a reconnect does not read them all again.
			if len(batch) == 0 && next == at && !gap {
				continue
			}
			// A sign-out while the store was being read must not get the batch.
			if _, ok := a.gate.Operator(r); !ok {
				return
			}
			b, _ := json.Marshal(struct {
				Events []view `json:"events"`
				Head   int64  `json:"head"`
				// Older rows than these were skipped.
				Gap bool `json:"gap,omitempty"`
			}{a.rows(r, a.narrow(r, batch, p.Filter)), next.ID, gap})
			if !send(append(append([]byte("event: events\ndata: "), b...), '\n', '\n')) {
				return
			}
			at, gap = next, false
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(keepAlive)
		}
	}
}

// fresh returns the matching events among the next ones stored after the id,
// in stored order, and the mark moved past every one read, matched or not, so
// a quiet filter does not rescan the same rows forever. A burst larger than
// one batch is left for the next push.
func (a *API) fresh(ctx context.Context, f Filter, at events.Mark) ([]events.Event, events.Mark, error) {
	read, err := a.src.After(ctx, at, tailBatch)
	if err != nil {
		return nil, at, err
	}
	c := f.Compile(a.now())
	var out []events.Event
	for _, e := range read {
		if events.Held(e.ID) {
			at.Held = max(at.Held, e.ID)
		} else {
			at.ID = max(at.ID, e.ID)
		}
		if c.Match(e) {
			out = append(out, e)
		}
	}
	return out, at, nil
}

func (a *API) listViews(w http.ResponseWriter, r *http.Request) {
	op, _ := a.gate.Operator(r)
	l, err := a.views.List(op.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "view store error")
		return
	}
	if l == nil {
		l = []View{}
	}
	reply(w, http.StatusOK, map[string]any{"views": l})
}

func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if dec.Decode(into) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

func (a *API) saveView(w http.ResponseWriter, r *http.Request) {
	op, ok := a.gate.Operator(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	var body struct{ Name, Query string }
	if !readBody(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxViewName {
		fail(w, http.StatusBadRequest, "name must be 1 to 60 characters")
		return
	}
	if len(body.Query) > maxViewQuery {
		fail(w, http.StatusBadRequest, "query too long")
		return
	}
	vals, err := url.ParseQuery(strings.TrimPrefix(body.Query, "?"))
	if err != nil {
		fail(w, http.StatusBadRequest, "bad query")
		return
	}
	p, err := ParseParams(vals)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	v, err := a.views.Save(op.ID, name, p.Values().Encode())
	switch {
	case errors.Is(err, ErrViewLimit):
		fail(w, http.StatusConflict, "too many saved views")
	case err != nil:
		fail(w, http.StatusInternalServerError, "view store error")
	default:
		reply(w, http.StatusOK, v)
	}
}

func (a *API) deleteView(w http.ResponseWriter, r *http.Request) {
	op, ok := a.gate.Operator(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	var body struct{ ID string }
	if !readBody(w, r, &body) {
		return
	}
	switch err := a.views.Delete(op.ID, body.ID); {
	case errors.Is(err, ErrViewNotFound):
		fail(w, http.StatusNotFound, "no such view")
	case err != nil:
		fail(w, http.StatusInternalServerError, "view store error")
	default:
		reply(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
