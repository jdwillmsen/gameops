package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

const (
	maxWait = 25 * time.Second
	minWait = time.Second
	// The cap was 1 KiB for a bare state report. A report can now carry what
	// a unit saw in a chest, up to 27 item kinds at about 40 bytes each plus
	// the position and time, which would not fit. Four times the old cap is
	// room for that and still too small to be a place to park data.
	maxEventLen = 4 << 10

	// A chest holds 27 stacks, so more kinds than that is not an observation.
	maxSeenItems = 27
)

// seenItemName is the shape of an item name on the wire, and of a block name
// in an observation's palette.
var seenItemName = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// API serves the routes a unit calls. They are not public: every caller shows a
// token and a request that came through the ingress is refused.
type API struct {
	store  Store
	units  roster.View
	auth   *unitauth.Auth
	notify func(unit string)
	now    func() time.Time

	// OnSeen receives what a unit saw, before its report is applied.
	// OnBlocks receives the box a unit observed, under the same terms.
	// OnTerminal receives an item that carries a job once a report leaves it
	// finished, including a task cancelled because its cancel_task was
	// reported done. It is a wake hint only: a repeated report fires it
	// again, it is not fired for cancels done in place or by CancelJob, and
	// it is lost if the process dies right after the store write. A consumer
	// must re-read the store rather than trust what it was handed. All
	// hooks are set before serving and run on the request, so must not block.
	OnSeen   func(unit string, s Seen)
	OnBlocks func(unit string, id uuid.UUID, b Blocks)
	// OnUnitEvent receives a unit's own account of something that happened to
	// it (a failed kit visit, a lost session), as the raw body so this package
	// need not know the event vocabulary. An error is answered as a bad
	// request and is not retried by the unit.
	OnTerminal  func(it Item)
	OnUnitEvent func(unit string, body []byte) error
	// Role reports the role a unit last claimed, or "" when it has not
	// reported a known one. Nil reads every unit as unknown.
	Role func(unit string) string
	// Held reports a unit that is to be handed no tasks, only commands. Nil
	// holds nothing.
	Held func(unit string) bool
	// Draining reports a unit being taken out of service, which is given no
	// new task but the one that empties it. Nil drains nothing.
	Draining func(unit string) bool
	// Signal is what a unit is told about being drained on every poll answer,
	// with work and without. Nil says nothing, which a unit takes as not
	// draining.
	Signal func(unit string) string
	// OnPoll receives the session, phase and kit failure a unit put on a poll,
	// all empty from a unit that sends none.
	OnPoll func(unit, session, phase, degraded string)

	mux   *http.ServeMux
	mu    sync.Mutex
	waits map[string]chan struct{}
	// sent is the drain signal each unit was last answered with.
	sent map[string]string
}

// Routes mounts the unit routes for the one token all units share.
func Routes(mux *http.ServeMux, s Store, units roster.View, token string, notify func(unit string)) *API {
	return RoutesWith(mux, s, units, unitauth.New(unitauth.Config{Shared: token}), notify)
}

// RoutesWith mounts the unit routes behind auth.
func RoutesWith(mux *http.ServeMux, s Store, units roster.View, auth *unitauth.Auth, notify func(unit string)) *API {
	if notify == nil {
		notify = func(string) {}
	}
	a := &API{store: s, units: units, auth: auth, notify: notify, now: time.Now, waits: map[string]chan struct{}{}, sent: map[string]string{}}
	a.mux = mux
	// With no token configured the routes do not exist, rather than existing
	// to refuse; a deployment that lost its secret looks like one without
	// the feature.
	if !auth.Enabled() {
		return a
	}
	mux.HandleFunc("GET /v1/units/{id}/work", a.guard(a.poll))
	mux.HandleFunc("POST /v1/units/{id}/events", a.guard(a.event))
	mux.HandleFunc("POST /v1/units/{id}/unit-events", a.guard(a.unitEvent))
	return a
}

// HandleUnit mounts another route a unit calls, behind the same checks as the
// work routes and, like them, only when a token is configured.
func (a *API) HandleUnit(pattern string, h func(http.ResponseWriter, *http.Request, string)) {
	if !a.auth.Enabled() {
		return
	}
	a.mux.HandleFunc(pattern, a.guard(h))
}

// HandleUnitMarked is HandleUnit for a route whose absence means something to
// a unit. Every answer, a refusal included, says the route is there, and it is
// mounted without a token too, to refuse rather than to look missing.
func (a *API) HandleUnitMarked(pattern string, h func(http.ResponseWriter, *http.Request, string)) {
	guarded := a.guard(h)
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(chestclaim.RouteHeader, "1")
		guarded(w, r)
	})
}

// Wake ends a waiting poll for unit so it can pick up new work.
func (a *API) Wake(unit string) {
	a.mu.Lock()
	if ch, ok := a.waits[unit]; ok {
		close(ch)
		delete(a.waits, unit)
	}
	a.mu.Unlock()
}

// waiter returns a channel closed by the next Wake. It is taken before the
// store is read, so work enqueued in between is not missed.
func (a *API) waiter(unit string) <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch, ok := a.waits[unit]
	if !ok {
		ch = make(chan struct{})
		a.waits[unit] = ch
	}
	return ch
}

// guard hands next the unit the caller may speak as, which for a unit's own
// token is only itself.
func (a *API) guard(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, ok := a.auth.Authenticate(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if caller.Kind != unitauth.KindShared && caller.Unit != id {
			// Refused before the roster is asked, so a unit learns nothing
			// about which other ids exist.
			a.auth.Speak(w, caller, id)
			return
		}
		if _, ok := a.units.Get(id); !ok {
			http.NotFound(w, r)
			return
		}
		if !a.auth.Speak(w, caller, id) {
			return
		}
		next(w, r, id)
	}
}

func parseWait(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return maxWait
	}
	return max(minWait, min(d, maxWait))
}

func pollKinds(r *http.Request) (string, bool) {
	values, ok := r.URL.Query()["kinds"]
	if !ok {
		return "", true
	}
	if len(values) != 1 || values[0] != "command" {
		return "", false
	}
	return "command", true
}

type wireItem struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Template json.RawMessage `json:"template,omitempty"`
	Command  json.RawMessage `json:"command,omitempty"`
}

// drainHeader is read by the unit under the same name.
const drainHeader = "X-Crew-Drain"

func (a *API) signal(w http.ResponseWriter, unit string) {
	if a.Signal == nil {
		return
	}
	s := a.Signal(unit)
	w.Header().Set(drainHeader, s)
	a.mu.Lock()
	a.sent[unit] = s
	a.mu.Unlock()
}

// signalChanged reports a unit that was last told something else about being
// drained, so that its poll is answered now rather than when the wait ends.
func (a *API) signalChanged(unit string) bool {
	if a.Signal == nil {
		return false
	}
	// Never having been told anything is the same as being in service.
	said := func(s string) string {
		if s == "" {
			return "off"
		}
		return s
	}
	s := a.Signal(unit)
	a.mu.Lock()
	defer a.mu.Unlock()
	return s != "unknown" && said(s) != said(a.sent[unit])
}

func (a *API) poll(w http.ResponseWriter, r *http.Request, unit string) {
	kinds, ok := pollKinds(r)
	if !ok {
		http.Error(w, "bad kinds", http.StatusBadRequest)
		return
	}
	// On arrival, so that a poll held open counts from when the unit sent it.
	if a.OnPoll != nil {
		a.OnPoll(unit, r.Header.Get("X-Crew-Session"), r.Header.Get("X-Crew-Phase"), r.Header.Get("X-Crew-Degraded"))
	}
	timer := time.NewTimer(parseWait(r.URL.Query().Get("wait")))
	defer timer.Stop()
	for {
		woken := a.waiter(unit)
		lane := kinds
		if a.Draining != nil && a.Draining(unit) && lane == "" {
			lane = LaneDrain
		}
		if a.Held != nil && a.Held(unit) {
			lane = "command"
		}
		it, ok, due, err := a.store.Next(r.Context(), unit, lane, a.now())
		if err != nil {
			storeError(w, r, err)
			return
		}
		if ok {
			a.signal(w, unit)
			wi := wireItem{ID: it.ID.String(), Kind: it.Kind}
			if it.Kind == KindCommand {
				wi.Command = it.Body
			} else {
				wi.Template = it.Body
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(wi)
			a.notify(unit)
			return
		}
		if a.signalChanged(unit) {
			a.signal(w, unit)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// An item delivered earlier may fall due again before the wait ends.
		var (
			redeliver <-chan time.Time
			rt        *time.Timer
		)
		if due > 0 {
			rt = time.NewTimer(due)
			redeliver = rt.C
		}
		select {
		case <-woken:
		case <-redeliver:
		case <-timer.C:
			a.signal(w, unit)
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			// Shutdown or a gone unit: nobody is left to read an answer.
			return
		}
		if rt != nil {
			rt.Stop()
		}
	}
}

type report struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Progress int    `json:"progress"`
	Reason   string `json:"reason"`
	// ReasonCode and SessionID are what a current unit sends beside the
	// reason. They are accepted so the report is not refused as an unknown
	// field, which made the unit send every failure twice; the history gets
	// both from the unit's state, where they cover tasks the queue never saw.
	ReasonCode string `json:"reason_code"`
	SessionID  string `json:"session_id"`
	// Raw so a malformed observation can be dropped without failing the
	// state report that carries it.
	Seen   json.RawMessage `json:"seen"`
	Blocks json.RawMessage `json:"blocks"`
}

// parseSeen returns false for anything that is not a well-formed observation.
func parseSeen(raw json.RawMessage) (Seen, bool) {
	var s Seen
	if len(raw) == 0 || string(raw) == "null" {
		return s, false
	}
	// Pointers so a missing coordinate is told apart from zero: a chest at
	// the origin is a place, an absent one is not an observation.
	var w struct {
		Chest *struct {
			X, Y, Z *int
		} `json:"chest"`
		Items   map[string]int `json:"items"`
		At      time.Time      `json:"at"`
		Partial bool           `json:"partial"`
	}
	if decodeStrict(bytes.NewReader(raw), &w) != nil || w.At.IsZero() || len(w.Items) > maxSeenItems ||
		w.Chest == nil || w.Chest.X == nil || w.Chest.Y == nil || w.Chest.Z == nil {
		return Seen{}, false
	}
	for name, n := range w.Items {
		if !seenItemName.MatchString(name) || n < 0 {
			return Seen{}, false
		}
	}
	s.Chest.X, s.Chest.Y, s.Chest.Z = *w.Chest.X, *w.Chest.Y, *w.Chest.Z
	s.Items, s.At, s.Partial = w.Items, w.At, w.Partial
	if s.Items == nil {
		s.Items = map[string]int{}
	}
	return s, true
}

func (a *API) event(w http.ResponseWriter, r *http.Request, unit string) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEventLen))
	dec.DisallowUnknownFields()
	var rep report
	err := dec.Decode(&rep)
	if err == nil {
		// A second value, or garbage after the first, is not our format.
		if _, e := dec.Token(); !errors.Is(e, io.EOF) {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "event too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(rep.ID)
	if err != nil {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	// Before Apply, so a tick that sees the final inspect done also sees the
	// stock it reported. Only the unit's own item counts, and a failed lookup
	// just skips the hook: Apply reports the real error below.
	if seen, ok := parseSeen(rep.Seen); ok && a.OnSeen != nil {
		if own, err := a.store.Get(r.Context(), id); err == nil && own.Unit == unit {
			a.OnSeen(unit, seen)
		}
	}
	if blocks, ok := parseBlocks(rep.Blocks); ok && a.OnBlocks != nil {
		// The same guard and the same terms as OnSeen: a unit reports its
		// own work, before the state it reports is applied.
		if own, err := a.store.Get(r.Context(), id); err == nil && own.Unit == unit {
			a.OnBlocks(unit, id, blocks)
		}
	}
	it, err := a.store.Apply(r.Context(), unit, id, rep.State, rep.Progress, rep.Reason)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrWrongUnit):
			http.NotFound(w, r)
		case errors.Is(err, ErrInvalid):
			http.Error(w, "bad event", http.StatusBadRequest)
		default:
			storeError(w, r, err)
		}
		return
	}
	if a.OnTerminal != nil {
		if it.JobID != nil && terminal(it.State) {
			a.OnTerminal(it)
		}
		if target, ok := CancelTarget(it); ok && it.State == Done {
			// Best effort: the wake is only a hint, and the cancel is stored.
			if t, err := a.store.Get(r.Context(), target); err == nil && t.JobID != nil && t.State == Cancelled {
				a.OnTerminal(t)
			}
		}
	}
	a.notify(unit)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) unitEvent(w http.ResponseWriter, r *http.Request, unit string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventLen))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "event too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	// A controller with nothing wired takes the event and drops it: the
	// unit's report is best effort and must not be told to retry.
	if a.OnUnitEvent != nil {
		if err := a.OnUnitEvent(unit, body); err != nil {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func storeError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, ErrUnavailable) {
		http.Error(w, "work store unavailable", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "work store error", http.StatusInternalServerError)
}
