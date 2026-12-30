package squad

// The unit routes take the tokens the work routes take, and refuse anything
// that passed the ingress exactly as the work routes do. The operator's
// order route reuses the signed-in operator session instead.

// The package lives at the minecraft tree's shared internal so both sides
// reach it: crew-control serves it, and crew's offline tests run the real
// routes against the real engine. It names no crew-control type, so the
// console hands its roster and its auth in through Units and Gate.

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

const (
	maxWait = 25 * time.Second
	minWait = time.Second
	// A waiting poll re-reads the squad this often even with no event, so
	// a member falling silent, which makes no request, still reaches the
	// units within a beat or two of the grace running out.
	rereadEvery = 2 * time.Second
	// A start point is a world coordinate; nothing outside the world's
	// bounds is one.
	maxCoord = 3e7
	// A hello, a status or a call-out is a few dozen bytes by contract; the
	// cap keeps a lost unit from becoming a place to park data.
	maxBodyLen = 1 << 10
	// A profile is the whole tuning surface — a default set and every
	// family override — so it is kilobytes where a hello is a line. The
	// cap keeps the same promise: nothing a unit posts may park data on a
	// squad.
	maxProfileLen = 64 << 10
	// A squad's display name is one line on the console.
	maxName = 24
	// A focus target is a mob name; anything longer is not one.
	maxTarget = 32
	// Battalion ids, battalion names and held weapons show on the public
	// stream and the console, so they stay one short printable line.
	maxLabel = 32
)

var (
	squadID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	// The message tables are closed: a unit gets exactly these, and a
	// kinds-not-in-the-table report is refused rather than round-tripped
	// with an unknown shape.
	roleRE    = regexp.MustCompile(`^(vanguard|striker|ranger)$`)
	orderRE   = regexp.MustCompile(`^(focus|hold|advance|regroup|retreat)$`)
	calloutRE = regexp.MustCompile(`^(low_health|need_heal|target_down|boss_phase)$`)
)

// Gate is the sign-in the operator route needs: it guards the route and
// names the operator who gave the order. crew-control passes its auth.Auth
// behind a small adapter; work.API takes the richer shape from it directly.
type Gate interface {
	Require(h http.Handler) http.Handler
	Operator(r *http.Request) (opID string, ok bool)
}

// Units is the roster lookup the unit routes need: a hello, a status or a
// call-out is only taken from a unit the console knows.
type Units interface {
	Has(unit string) bool
}

type API struct {
	// Visible says which units a public read may show; nil shows all.
	Visible func(*http.Request) func(unit string) bool

	store squadBackend
	units Units
	auth  *unitauth.Auth
	now   func() time.Time
	// reread is the poll's silence re-read beat; tests shorten it.
	reread time.Duration

	// waits holds, per squad, the channels of open long polls; a new order
	// or call-out closes them all, so a waiting unit answers at once
	// instead of riding out its wait.
	mu    sync.Mutex
	waits map[string]map[chan struct{}]struct{}

	// The console stream is separate from the unit waits so a slow viewer
	// can never hold up a squad's poll.
	streamMu        sync.Mutex
	streams         int
	streamEvery     time.Duration
	streamKeepalive time.Duration
}

// squadBackend is the store surface the routes use; the concrete Store
// satisfies it, and tests may hand a thin wrapper over one to hold a
// read at a chosen point.
type squadBackend interface {
	Hello(Hello)
	Status(statusIn)
	Callout(calloutIn, time.Time)
	Order(orderIn)
	SetStart(squadID string, p position) bool
	SetProfile(squadID string, p profileWire) bool
	Profile(squadID string) (profileWire, bool)
	SetDuel(squadID string, d duelWire) (changed bool, err error)
	Duel(squadID string) (duelWire, bool)
	LabCrew() []string
	Has(id string) bool
	Member(squadID, unit string) bool
	Delta(id string, since int64) (Delta, bool)
	consoleSnapshot() consoleList
	consoleSquad(id string) (consoleSquad, bool)
}

// Routes registers the public reads and, with a token configured, the
// unit-facing writes. With no token the unit routes do not exist rather
// than exist to refuse, as the work routes do.
func Routes(mux *http.ServeMux, st *Store, units Units, token string) *API {
	return RoutesWith(mux, st, units, unitauth.New(unitauth.Config{Shared: token}))
}

// RoutesWith is Routes with the unit routes behind auth.
func RoutesWith(mux *http.ServeMux, st *Store, units Units, auth *unitauth.Auth) *API {
	a := &API{store: st, units: units, auth: auth, now: time.Now,
		reread:      rereadEvery,
		waits:       map[string]map[chan struct{}]struct{}{},
		streamEvery: defaultStreamEvery, streamKeepalive: defaultStreamKeepalive}
	if n, ok := units.(UnitNamer); ok {
		st.mu.Lock()
		st.nameOf = n.NameOf
		st.mu.Unlock()
	}
	// Literal reads are public views. They carry the same console-safe
	// shape as the stream: no member position and no operator id; the
	// unit-facing poll serves both behind its token.
	mux.HandleFunc("GET /v1/squads/stream", a.streamSquads)
	mux.HandleFunc("GET /v1/squads", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, a.visibleList(r, st.consoleSnapshot()))
	})
	mux.HandleFunc("GET /v1/squads/{id}", func(w http.ResponseWriter, r *http.Request) {
		v, ok := st.consoleSquad(r.PathValue("id"))
		if ok && a.Visible != nil {
			v, ok = narrowSquad(v, a.Visible(r))
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, v)
	})
	if !auth.Enabled() {
		return a
	}
	mux.HandleFunc("POST /v1/squads/{id}/hello", a.guard(a.hello))
	mux.HandleFunc("POST /v1/squads/{id}/status", a.guard(a.status))
	mux.HandleFunc("POST /v1/squads/{id}/callout", a.guard(a.callout))
	mux.HandleFunc("GET /v1/squads/{id}/orders", a.reading(a.orders))
	mux.HandleFunc("GET /v1/squads/{id}/profile", a.reading(a.getProfile))
	mux.HandleFunc("PUT /v1/squads/{id}/profile", a.training(a.putProfile))
	mux.HandleFunc("GET /v1/squads/{id}/duel", a.reading(a.getDuel))
	mux.HandleFunc("PUT /v1/squads/{id}/duel", a.training(a.putDuel))
	return a
}

// MountOperator registers the operator order route. Without sign-in on it
// still exists and answers 401, as the other operator routes do.
func (a *API) MountOperator(mux *http.ServeMux, g Gate) {
	mux.Handle("POST /v1/squads/{id}/order", g.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, _ := g.Operator(r)
		a.order(w, r, op)
	})))
	// Where the squad regroups is an operator's call: a unit has no say in
	// it, and the shared token would let any of them move another squad's.
	mux.Handle("POST /v1/squads/{id}/start", g.Require(http.HandlerFunc(a.start)))
}

// guard lets in an accepted caller. Each handler then says what that caller
// may do, since the unit is named in the path on some and the body on others.
func (a *API) guard(next func(http.ResponseWriter, *http.Request, unitauth.Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if caller, ok := a.auth.Authenticate(w, r); ok {
			next(w, r, caller)
		}
	}
}

// reading is a guard for what a squad is told.
func (a *API) reading(next http.HandlerFunc) http.HandlerFunc {
	return a.guard(func(w http.ResponseWriter, r *http.Request, c unitauth.Caller) {
		if a.auth.Read(w, c, r.PathValue("id")) {
			next(w, r)
		}
	})
}

// training is a guard for how a squad fights.
func (a *API) training(next http.HandlerFunc) http.HandlerFunc {
	return a.guard(func(w http.ResponseWriter, r *http.Request, c unitauth.Caller) {
		if a.auth.Train(w, c, r.PathValue("id")) {
			next(w, r)
		}
	})
}

// speaking takes the unit a report is from out of the caller's token. A body
// naming another unit is refused; one naming none is filled in. A unit's token
// speaks only in the squad it is declared in.
func (a *API) speaking(w http.ResponseWriter, c unitauth.Caller, squad string, unit *string) bool {
	if *unit == "" {
		*unit = c.Unit
	}
	// The shared token names nobody, so an unknown unit is left for the
	// handler to refuse as a bad report.
	if c.Kind == unitauth.KindShared && !a.units.Has(*unit) {
		return true
	}
	return a.auth.Speak(w, c, *unit) && a.auth.Read(w, c, squad)
}

// decodeStrict reads one JSON body of at most limit with the field table
// closed; a second value after the first is not part of any of our
// formats.
func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, e := dec.Token(); !errors.Is(e, io.EOF) {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, "bad body", http.StatusBadRequest)
		return false
	}
	return true
}

// helloBody is one unit's claim. The path names the squad it says it is
// joining; the body says who it is and what it will be there. The
// battalion fields nest the squad, data only.
type helloBody struct {
	Unit          string `json:"unit"`
	SquadName     string `json:"squad_name,omitempty"`
	Role          string `json:"role"`
	Battalion     string `json:"battalion,omitempty"`
	BattalionName string `json:"battalion_name,omitempty"`
}

// shortPrintable bounds a wire field that shows on the public stream and
// the console: at most n printable characters, so a claim or a held weapon
// stays one readable line whatever a lost unit says.
func shortPrintable(s string, n int) bool {
	if utf8.RuneCountInString(s) > n {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func (a *API) hello(w http.ResponseWriter, r *http.Request, c unitauth.Caller) {
	var b helloBody
	if !decodeStrict(w, r, maxBodyLen, &b) {
		return
	}
	if !a.speaking(w, c, r.PathValue("id"), &b.Unit) {
		return
	}
	if !a.units.Has(b.Unit) ||
		!squadID.MatchString(r.PathValue("id")) ||
		!roleRE.MatchString(b.Role) ||
		utf8.RuneCountInString(b.SquadName) > maxName ||
		!shortPrintable(b.Battalion, maxLabel) ||
		!shortPrintable(b.BattalionName, maxLabel) {
		http.Error(w, "bad hello", http.StatusBadRequest)
		return
	}
	a.store.Hello(Hello{
		Unit:          b.Unit,
		Squad:         r.PathValue("id"),
		SquadName:     b.SquadName,
		Role:          role(b.Role),
		Battalion:     b.Battalion,
		BattalionName: b.BattalionName,
	})
	// A hello can move the chain of command; the waiters re-read the
	// answer's revision and keep waiting when nothing changed.
	a.broadcast(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// statusBody is one unit's own report of how it is. Alive is not a field:
// the store reads a zero heart as dead, and nothing else.
type statusBody struct {
	Unit   string   `json:"unit"`
	HP     float64  `json:"hp"`
	Food   int      `json:"food"`
	Weapon string   `json:"weapon"`
	Pos    position `json:"pos"`
}

func (a *API) status(w http.ResponseWriter, r *http.Request, c unitauth.Caller) {
	var b statusBody
	if !decodeStrict(w, r, maxBodyLen, &b) {
		return
	}
	if !a.speaking(w, c, r.PathValue("id"), &b.Unit) {
		return
	}
	if !a.units.Has(b.Unit) || b.Food < 0 || b.Food > 20 ||
		!shortPrintable(b.Weapon, maxLabel) ||
		!validCoord(b.Pos.X) || !validCoord(b.Pos.Y) || !validCoord(b.Pos.Z) {
		http.Error(w, "bad status", http.StatusBadRequest)
		return
	}
	// A unit may report to the squad it belongs to without naming it; the
	// claim itself says where it sits after a restart of the store.
	a.store.Status(statusIn{Unit: b.Unit, Squad: r.PathValue("id"), HP: b.HP,
		Food: b.Food, Weapon: b.Weapon, Pos: b.Pos})
	// A report can move the leader or where it stands; the waiters re-read
	// the answer's revision and keep waiting when nothing changed.
	a.broadcast(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) callout(w http.ResponseWriter, r *http.Request, c unitauth.Caller) {
	var b struct {
		Unit string `json:"unit"`
		Kind string `json:"kind"`
	}
	if !decodeStrict(w, r, maxBodyLen, &b) {
		return
	}
	if !a.speaking(w, c, r.PathValue("id"), &b.Unit) {
		return
	}
	id := r.PathValue("id")
	if !a.units.Has(b.Unit) || !calloutRE.MatchString(b.Kind) {
		http.Error(w, "bad callout", http.StatusBadRequest)
		return
	}
	if !a.store.Has(id) {
		http.NotFound(w, r)
		return
	}
	if !a.store.Member(id, b.Unit) {
		http.Error(w, "not a member", http.StatusConflict)
		return
	}
	a.store.Callout(calloutIn{Squad: id, Kind: b.Kind, From: b.Unit}, a.now())
	// Calls and orders both advance the cursor, so both wake the waiters.
	a.broadcast(id)
	w.WriteHeader(http.StatusNoContent)
}

// startBody sets where the squad regroups. Every coordinate is required, so
// an empty body cannot silently set the origin.
type startBody struct {
	Pos *struct {
		X *float64 `json:"x"`
		Y *float64 `json:"y"`
		Z *float64 `json:"z"`
	} `json:"pos"`
}

// validCoord says a coordinate is a number inside the world.
func validCoord(c float64) bool {
	return !math.IsNaN(c) && !math.IsInf(c, 0) && math.Abs(c) <= maxCoord
}

func (a *API) start(w http.ResponseWriter, r *http.Request) {
	var b startBody
	if !decodeStrict(w, r, maxBodyLen, &b) {
		return
	}
	if b.Pos == nil || b.Pos.X == nil || b.Pos.Y == nil || b.Pos.Z == nil ||
		!validCoord(*b.Pos.X) || !validCoord(*b.Pos.Y) || !validCoord(*b.Pos.Z) {
		http.Error(w, "bad start", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	if !a.store.SetStart(id, position{X: *b.Pos.X, Y: *b.Pos.Y, Z: *b.Pos.Z}) {
		http.NotFound(w, r)
		return
	}
	a.broadcast(id)
	w.WriteHeader(http.StatusNoContent)
}

// orderBody is one operator instruction. Target points a focus order at a
// named threat; the other kinds carry none.
type orderBody struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}

func (a *API) order(w http.ResponseWriter, r *http.Request, op string) {
	var b orderBody
	if !decodeStrict(w, r, maxBodyLen, &b) {
		return
	}
	if !orderRE.MatchString(b.Kind) || utf8.RuneCountInString(b.Target) > maxTarget {
		http.Error(w, "bad order", http.StatusBadRequest)
		return
	}
	// An order must land on a squad that exists: an operator reading an
	// empty console should see that, not a 202 into nothing.
	id := r.PathValue("id")
	if !a.store.Has(id) {
		http.NotFound(w, r)
		return
	}
	a.store.Order(orderIn{Squad: id, Kind: b.Kind, Target: b.Target, By: op})
	a.broadcast(id)
	w.WriteHeader(http.StatusAccepted)
}

// getProfile serves the squad's current tactics profile. A squad nobody
// handed one answers 404: the unit reads that as "fight on the shipped
// defaults", which is also what a unit with no profile route does.
func (a *API) getProfile(w http.ResponseWriter, r *http.Request) {
	p, ok := a.store.Profile(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// putProfile stores a new tactics profile. Only a lab squad takes one:
// the mark is the squad's id, so a trainer pointed at a production
// squad is refused here no matter what token it holds. The shape is the
// mirrored contract; the bounds clamp runs on the unit that loads it.
func (a *API) putProfile(w http.ResponseWriter, r *http.Request) {
	var p profileWire
	if !decodeStrict(w, r, maxProfileLen, &p) {
		return
	}
	if !p.valid() {
		http.Error(w, "bad profile", http.StatusBadRequest)
		return
	}
	// The same order as a call-out: the body is judged first, then the
	// squad, then the right to speak on it.
	id := r.PathValue("id")
	if !a.store.Has(id) {
		http.NotFound(w, r)
		return
	}
	if !labSquad(id) {
		http.Error(w, "not a lab squad", http.StatusForbidden)
		return
	}
	if !a.store.SetProfile(id, p) {
		http.NotFound(w, r)
		return
	}
	// A stored profile is news for every parked poll: the revision moved,
	// so the waiters answer and carry the new profileSeq.
	a.broadcast(id)
	w.WriteHeader(http.StatusNoContent)
}

// orders long-polls the squad's messages: everything appended since the
// unit's cursor, the standing order and where the leader stands. A poll
// with nothing new waits up to the asked-for bound, and answers as soon as
// an order or call-out lands.
func (a *API) orders(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	since, err := parseSince(r.URL.Query().Get("since"))
	if err != nil {
		http.Error(w, "bad since", http.StatusBadRequest)
		return
	}
	rev, hasRev, err := parseRev(r.URL.Query().Get("rev"))
	if err != nil {
		http.Error(w, "bad rev", http.StatusBadRequest)
		return
	}
	timer := time.NewTimer(parseWait(r.URL.Query().Get("wait")))
	defer timer.Stop()
	beat := time.NewTicker(a.reread)
	defer beat.Stop()
	for {
		// The waiter registers before the state is read: a broadcast that
		// lands in between is caught by the read-after-wake, where a
		// waiter only registered afterwards would sleep through it.
		wake := a.waiter(id)
		d, ok := a.store.Delta(id, since)
		if !ok {
			a.dropWaiter(id, wake)
			http.NotFound(w, r)
			return
		}
		// A first poll (since=0), anything appended past the cursor, or the
		// standing order riding along answers at once: a joining unit must
		// see the leader and its orders without waiting this turn out. The
		// standing order is there for a unit that missed only the leader's
		// turn. A unit that echoed the revision it last saw also answers
		// the moment the leader line changed and no message moved the
		// cursor to say so; without an echoed revision there is no
		// comparison to make, so the poll keeps its wait. A cursor past
		// the squad's own cursor is a restart of the log under an old
		// client: the resync read answers at once.
		past := since > d.Cursor
		staleRev := hasRev && rev != d.Rev
		if since == 0 || past || staleRev || d.Cursor > since || len(d.Orders) > 0 || len(d.Callouts) > 0 {
			a.dropWaiter(id, wake)
			writeJSON(w, http.StatusOK, d)
			return
		}
		select {
		case <-wake:
		case <-beat.C:
			a.dropWaiter(id, wake)
		case <-timer.C:
			a.dropWaiter(id, wake)
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			// Shutdown: nobody is left to read an answer.
			a.dropWaiter(id, wake)
			return
		}
	}
}

// parseSince reads a non-negative cursor; anything a unit cannot have is
// refused rather than quietly reinterpreted.
func parseSince(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	n, err := json.Number(s).Int64()
	if err != nil || n < 0 {
		return 0, errors.New("since must be a non-negative integer")
	}
	return n, nil
}

// parseRev reads the revision a unit last saw and whether it spoke one;
// an absent revision is a first poll or an older client, which has no
// comparison to make and so keeps the pure long-poll wait.
func parseRev(s string) (int64, bool, error) {
	if s == "" {
		return -1, false, nil
	}
	n, err := json.Number(s).Int64()
	if err != nil || n < 0 {
		return 0, false, errors.New("rev must be a non-negative integer")
	}
	return n, true, nil
}

func parseWait(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return maxWait
	}
	return max(minWait, min(d, maxWait))
}

// waiter registers a fresh channel the next broadcast for that squad
// closes. It hands the channel back at registration so the poll can take
// it out again on the way past.
func (a *API) waiter(squad string) chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	g, ok := a.waits[squad]
	if !ok {
		g = map[chan struct{}]struct{}{}
		a.waits[squad] = g
	}
	g[ch] = struct{}{}
	return ch
}

// dropWaiter takes one poll's channel back out: a finished poll leaves
// nothing behind for a later broadcast to close. A channel a broadcast
// already closed is only a map entry then, and removing it is harmless.
func (a *API) dropWaiter(squad string, ch chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if g, ok := a.waits[squad]; ok {
		delete(g, ch)
		if len(g) == 0 {
			delete(a.waits, squad)
		}
	}
}

// broadcast closes every open poll for the squad. The closing of one of
// these channels unblocks exactly the goroutine waiting on it.
func (a *API) broadcast(squad string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.waits[squad] {
		close(ch)
	}
	delete(a.waits, squad)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
