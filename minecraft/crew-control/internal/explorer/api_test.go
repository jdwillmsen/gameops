package explorer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
)

type gate struct{ op string }

func (g gate) Require(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.op == "" {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (g gate) Operator(*http.Request) (auth.Operator, bool) {
	return auth.Operator{ID: g.op}, g.op != ""
}

func setup(t *testing.T, op string) (*API, *events.Memory, *http.ServeMux) {
	t.Helper()
	mem := events.NewMemory()
	a := NewAPI(StoreSource{mem}, NewMemoryViews(), gate{op})
	a.now = func() time.Time { return t0.Add(time.Hour) }
	mux := http.NewServeMux()
	a.Mount(mux)
	return a, mem, mux
}

func put(t *testing.T, mem *events.Memory, es ...events.Event) {
	t.Helper()
	for i := range es {
		es[i].ID = 0
	}
	if err := mem.Append(context.Background(), es); err != nil {
		t.Fatal(err)
	}
}

func do(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestEverythingNeedsSignIn(t *testing.T) {
	_, mem, mux := setup(t, "")
	put(t, mem, sample()...)
	for _, c := range [][2]string{
		{"GET", "/v1/explorer/events"}, {"GET", "/v1/explorer/tail"}, {"GET", "/v1/explorer/views"},
		{"GET", "/v1/explorer/unit-names"},
		{"POST", "/v1/explorer/views"}, {"POST", "/v1/explorer/views/delete"},
	} {
		rec := do(mux, c[0], c[1], `{}`)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%v: %d", c, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "crew-0") {
			t.Errorf("%v leaked events", c)
		}
	}
}

type units struct {
	started bool
	recs    []lifecycle.Record
}

func (u units) Started() bool { return u.started }

func (u units) List(retired bool) []lifecycle.Record {
	var out []lifecycle.Record
	for _, r := range u.recs {
		if retired || r.State != lifecycle.Retired {
			out = append(out, r)
		}
	}
	return out
}

func TestUnitNamesIncludeRetiredAndCarryNothingElse(t *testing.T) {
	a, _, mux := setup(t, "owner")
	a.Units = units{started: true, recs: []lifecycle.Record{
		{ID: "crew-01", Name: "Agate", World: "crew-lab", Role: "miner", State: lifecycle.Ready, Reason: "token_rejected"},
		{ID: "crew-03", Name: "Opal", World: "crew-lab", State: lifecycle.Retired, Reason: "retired", SessionID: "s1", Degraded: "missing_tool"},
	}}
	rec := do(mux, "GET", "/v1/explorer/unit-names", "")
	want := `[{"id":"crew-01","name":"Agate","retired":false},{"id":"crew-03","name":"Opal","retired":true}]` + "\n"
	if rec.Code != 200 || rec.Body.String() != want {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q", got)
	}
	if rec := do(mux, "POST", "/v1/explorer/unit-names", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
}

func TestSignedOutUnitNamesRefusedLikeEvents(t *testing.T) {
	a, _, mux := setup(t, "")
	a.Units = units{started: true, recs: []lifecycle.Record{{ID: "crew-03", Name: "Opal", State: lifecycle.Retired}}}
	got, want := do(mux, "GET", "/v1/explorer/unit-names", ""), do(mux, "GET", "/v1/explorer/events", "")
	if got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Fatalf("%d %s, events answers %d %s", got.Code, got.Body, want.Code, want.Body)
	}
}

// An empty list from a tracker still reading its history would read as no units.
func TestUnitNamesBeforeHistoryIsRead(t *testing.T) {
	a, _, mux := setup(t, "owner")
	if rec := do(mux, "GET", "/v1/explorer/unit-names", ""); rec.Code != 503 {
		t.Fatalf("no tracker: %d", rec.Code)
	}
	a.Units = units{}
	if rec := do(mux, "GET", "/v1/explorer/unit-names", ""); rec.Code != 503 {
		t.Fatalf("not started: %d", rec.Code)
	}
}

func TestQueryRoute(t *testing.T) {
	_, mem, mux := setup(t, "owner")
	es := sample()
	es[2].Pos = &events.Pos{X: 1, Y: 2, Z: 3}
	put(t, mem, es...)
	rec := do(mux, "GET", "/v1/explorer/events?severity=crit,warn&sort=unit&limit=1", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	var out struct {
		Events []view
		Total  int
		Next   string
		Head   int64
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 2 || len(out.Events) != 1 || out.Next == "" || out.Head != 4 || out.Events[0].Unit != "crew-02" {
		t.Fatalf("%+v", out)
	}
	cursor := out.Next
	out.Next = ""
	rec = do(mux, "GET", "/v1/explorer/events?severity=crit,warn&sort=unit&limit=1&cursor="+cursor, "")
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Events[0].Pos == nil || out.Events[0].Unit != "crew-01" || out.Next != "" {
		t.Fatalf("%+v", out)
	}
	if rec := do(mux, "GET", "/v1/explorer/events?severity=loud", ""); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	if rec := do(mux, "GET", "/v1/explorer/events?cursor=zzz", ""); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

func TestPagedSourceMatchesSnapshot(t *testing.T) {
	mem := events.NewMemory()
	put(t, mem, bigSet(450)...)
	// Hiding the snapshot fast path forces the paging fallback.
	got, err := StoreSource{pageOnly{mem}}.Load(context.Background(), Window{})
	if err != nil || len(got.Events) != 450 || got.Truncated {
		t.Fatalf("%d %v %v", len(got.Events), got.Truncated, err)
	}
}

type pageOnly struct{ events.Store }

func TestSavedViewsArePerOperatorAndValidated(t *testing.T) {
	a, _, mux := setup(t, "owner")
	rec := do(mux, "POST", "/v1/explorer/views", `{"name":" No pickup ","query":"?q=no+pickup&severity=warn&sort=unit"}`)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	var v View
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Name != "No pickup" || v.Query != "q=no+pickup&severity=warn&sort=unit" {
		t.Fatalf("%+v", v)
	}
	// Same name replaces rather than duplicating.
	do(mux, "POST", "/v1/explorer/views", `{"name":"No pickup","query":"kind=died"}`)
	if l, _ := a.views.List("owner"); len(l) != 1 || l[0].Query != "kind=died" {
		t.Fatalf("%+v", l)
	}
	for _, body := range []string{`{"name":"","query":""}`, `{"name":"x","query":"severity=loud"}`, `{"name":"x","query":"%zz"}`, `{"name":"x","query":"","extra":1}`, `not json`, `{"name":"` + strings.Repeat("a", 61) + `","query":""}`} {
		if rec := do(mux, "POST", "/v1/explorer/views", body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if l, _ := a.views.List("someone-else"); len(l) != 0 {
		t.Fatal("views leaked across operators")
	}
	if err := a.views.Delete("someone-else", v.ID); err != ErrViewNotFound {
		t.Fatalf("other operator deleted a view: %v", err)
	}
	rec = do(mux, "GET", "/v1/explorer/views", "")
	if !strings.Contains(rec.Body.String(), v.ID) {
		t.Fatal(rec.Body)
	}
	if rec := do(mux, "POST", "/v1/explorer/views/delete", `{"id":"`+v.ID+`"}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec := do(mux, "POST", "/v1/explorer/views/delete", `{"id":"`+v.ID+`"}`); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestViewLimit(t *testing.T) {
	m := NewMemoryViews()
	for i := range maxViews {
		if _, err := m.Save("o", string(rune('a'+i%26))+strings.Repeat("x", i/26), ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Save("o", "one too many", ""); err != ErrViewLimit {
		t.Fatal(err)
	}
}

func TestTailPushesOnlyNewMatchingEvents(t *testing.T) {
	a, mem, mux := setup(t, "owner")
	a.every = 10 * time.Millisecond
	put(t, mem, sample()...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/explorer/tail?severity=crit&after=4", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatal(ct)
	}
	// Written after the tail connected: one that matches, one that does not.
	start := time.Now()
	put(t, mem, ev(0, "crew-03", "online", "ok", 5*time.Second, `{}`), ev(0, "crew-03", "died", "crit", 6*time.Second, `{}`))
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var out struct {
			Events []view
			Head   int64
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Events) != 1 || out.Events[0].Kind != "died" || out.Head != 6 {
			t.Fatalf("%+v", out)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("took %v", d)
		}
		return
	}
	t.Fatal("stream ended without an event")
}

// liveGate is a session that can end while a request is still open.
type liveGate struct {
	gate
	out atomic.Bool
}

func (g *liveGate) Operator(r *http.Request) (auth.Operator, bool) {
	if g.out.Load() {
		return auth.Operator{}, false
	}
	return g.gate.Operator(r)
}

func TestTailEndsWithTheSession(t *testing.T) {
	mem := events.NewMemory()
	g := &liveGate{gate: gate{"owner"}}
	a := NewAPI(StoreSource{mem}, NewMemoryViews(), g)
	a.now = func() time.Time { return t0.Add(time.Hour) }
	a.every = 10 * time.Millisecond
	mux := http.NewServeMux()
	a.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/explorer/tail", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	// The event is stored after the sign-out, so none of it may arrive.
	g.out.Store(true)
	put(t, mem, ev(0, "crew-03", "died", "crit", 5*time.Second, `{}`))
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("the tail stayed open after sign-out: %v", err)
	}
	if strings.Contains(string(body), "data: ") {
		t.Fatalf("events sent after sign-out: %s", body)
	}
}

func TestTailCapAndBadAfter(t *testing.T) {
	a, _, mux := setup(t, "owner")
	if rec := do(mux, "GET", "/v1/explorer/tail?after=-1", ""); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	a.tails = map[string]int{"other": maxTails}
	if rec := do(mux, "GET", "/v1/explorer/tail", ""); rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	if len(a.tails) != 1 || a.tails["other"] != maxTails {
		t.Fatalf("rejected tail leaked a slot: %v", a.tails)
	}
}

func TestUnavailableStoreIs503(t *testing.T) {
	l := &events.Lazy{}
	a := NewAPI(StoreSource{l}, NewMemoryViews(), gate{"owner"})
	mux := http.NewServeMux()
	a.Mount(mux)
	if rec := do(mux, "GET", "/v1/explorer/events", ""); rec.Code != 503 {
		t.Fatal(rec.Code)
	}
}

// frames reads a tail's event stream until it ends.
func frames(t *testing.T, srv *httptest.Server, path string) <-chan frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	out := make(chan frame, 64)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			var f frame
			if ok && json.Unmarshal([]byte(data), &f) == nil {
				out <- f
			}
		}
	}()
	return out
}

type frame struct {
	Gap    bool
	Events []view
	Head   int64
}

// take reads frames until n events have arrived.
func take(t *testing.T, ch <-chan frame, n int) []view {
	t.Helper()
	var got []view
	late := time.After(2 * time.Second)
	for len(got) < n {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatalf("stream ended after %d of %d events", len(got), n)
			}
			got = append(got, f.Events...)
		case <-late:
			t.Fatalf("got %d of %d events", len(got), n)
		}
	}
	return got
}

// asDeployed reads the way the server does: through the fallback store, which
// pages rather than handing over a snapshot.
func asDeployed(t *testing.T, primary events.Store) (*API, *http.ServeMux, *events.Fallback) {
	t.Helper()
	fb := events.NewFallback(logging.New("error"))
	fb.SetPrimary(primary)
	a := NewAPI(StoreSource{fb}, NewMemoryViews(), gate{"owner"})
	a.now = func() time.Time { return t0.Add(time.Hour) }
	a.every = 10 * time.Millisecond
	mux := http.NewServeMux()
	a.Mount(mux)
	return a, mux, fb
}

// An event posted late, or stored while the browser was away, carries an old
// time of its own and is still new to the viewer.
func TestTailFindsLateEventsByIDNotAge(t *testing.T) {
	mem := events.NewMemory()
	_, mux, _ := asDeployed(t, mem)
	put(t, mem, sample()...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	// The test clock is an hour after t0, so these are 90 seconds and half an
	// hour old: one posted late, one from a long disconnect.
	put(t, mem,
		ev(0, "crew-03", "died", "crit", time.Hour-90*time.Second, `{}`),
		ev(0, "crew-03", "died", "crit", 30*time.Minute, `{}`))
	got := take(t, frames(t, srv, "/v1/explorer/tail?after=4"), 2)
	ids := []int64{got[0].ID, got[1].ID}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{5, 6}) {
		t.Fatalf("%v", ids)
	}
}

// The head a history answer hands the tail is the newest id stored, not the
// newest in the window asked for.
func TestQueryHeadIsTheNewestStoredID(t *testing.T) {
	mem := events.NewMemory()
	_, mux, _ := asDeployed(t, mem)
	put(t, mem, sample()...)
	rec := do(mux, "GET", "/v1/explorer/events?until="+t0.Add(time.Second).Format(time.RFC3339), "")
	var out struct{ Head *int64 }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Head == nil || *out.Head != 4 {
		t.Fatalf("%s", rec.Body)
	}
}

// stalled is a client that stopped reading after the first write. A write with
// a deadline fails as one would when it passed; one without never returns.
type stalled struct {
	*httptest.ResponseRecorder
	writes   int
	deadline time.Time
	release  chan struct{}
}

func (s *stalled) SetWriteDeadline(t time.Time) error { s.deadline = t; return nil }

func (s *stalled) Write(b []byte) (int, error) {
	if s.writes++; s.writes == 1 {
		return len(b), nil
	}
	if s.deadline.IsZero() {
		<-s.release
	}
	return 0, os.ErrDeadlineExceeded
}

func TestStalledTailGivesItsSlotBack(t *testing.T) {
	a, mem, mux := setup(t, "owner")
	a.every = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	w := &stalled{ResponseRecorder: httptest.NewRecorder(), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/v1/explorer/tail?after=0", nil).WithContext(ctx))
	}()
	t.Cleanup(func() { cancel(); close(w.release); <-done })
	put(t, mem, ev(0, "crew-03", "died", "crit", 5*time.Second, `{}`))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a write to a stalled reader never ended")
	}
	if d := time.Until(w.deadline); d <= 3*time.Second || d > 5*time.Second {
		t.Fatalf("deadline %v ahead", d)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.tails) != 0 {
		t.Fatalf("slots still held: %v", a.tails)
	}
}

// named is a gate where the request says who is signed in.
type named struct{ gate }

func (named) Operator(r *http.Request) (auth.Operator, bool) {
	return auth.Operator{ID: r.URL.Query().Get("as")}, true
}

func TestOneOperatorCannotTakeEveryTail(t *testing.T) {
	a := NewAPI(StoreSource{events.NewMemory()}, NewMemoryViews(), named{})
	mux := http.NewServeMux()
	a.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open := func(who string) int {
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/explorer/tail?as="+who, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res.StatusCode
	}
	for i := range 4 {
		if code := open("owner"); code != 200 {
			t.Fatalf("tail %d: %d", i, code)
		}
	}
	if code := open("owner"); code != http.StatusTooManyRequests {
		t.Fatalf("fifth tail of one operator: %d", code)
	}
	if code := open("other"); code != 200 {
		t.Fatalf("another operator: %d", code)
	}
}

// A burst larger than one push arrives in stored order, each event once,
// however the events' own times are ordered.
func TestTailBatchesAreOrderedByID(t *testing.T) {
	mem := events.NewMemory()
	_, mux, _ := asDeployed(t, mem)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	es := make([]events.Event, 2*tailBatch+50)
	for i := range es {
		es[i] = ev(0, "crew-01", "online", "ok", time.Duration(len(es)-i)*time.Second, `{}`)
	}
	ch := frames(t, srv, "/v1/explorer/tail?after=0")
	put(t, mem, es...)
	var got []view
	late := time.After(5 * time.Second)
	for len(got) < len(es) {
		select {
		case f := <-ch:
			if len(f.Events) > tailBatch || (len(f.Events) > 0 && f.Head != f.Events[len(f.Events)-1].ID) {
				t.Fatalf("batch of %d, head %d", len(f.Events), f.Head)
			}
			got = append(got, f.Events...)
		case <-late:
			t.Fatalf("got %d of %d", len(got), len(es))
		}
	}
	for i, e := range got {
		if e.ID != int64(i+1) {
			t.Fatalf("position %d holds id %d", i, e.ID)
		}
	}
}

// down is a database that stopped answering.
type down struct{ events.Store }

var errDown = errors.New("connection refused")

func (down) Append(context.Context, []events.Event) error { return errDown }
func (down) Query(context.Context, events.Query) (events.Page, error) {
	return events.Page{}, errDown
}

// A browser that had read up to the database's newest id still sees what is
// held in memory while the database is away, once each.
func TestTailCursorSurvivesAnOutage(t *testing.T) {
	db := events.NewMemory()
	_, mux, fb := asDeployed(t, db)
	put(t, db, sample()...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail?after=4")
	fb.SetPrimary(down{db})
	es := make([]events.Event, tailBatch+10)
	for i := range es {
		es[i] = ev(0, "crew-01", "online", "ok", time.Duration(i)*time.Millisecond, `{}`)
	}
	if err := fb.Append(context.Background(), es); err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, e := range take(t, ch, len(es)) {
		seen[e.ID] = true
	}
	if len(seen) != len(es) {
		t.Fatalf("%d distinct of %d", len(seen), len(es))
	}
	// Further polls repeat nothing and hand out no held id as the head.
	select {
	case f := <-ch:
		t.Fatalf("sent again: %d events, head %d", len(f.Events), f.Head)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTailOpenedDuringAnOutageSeesHeldEvents(t *testing.T) {
	db := events.NewMemory()
	_, mux, fb := asDeployed(t, db)
	fb.SetPrimary(down{db})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail")
	if err := fb.Append(context.Background(), []events.Event{ev(0, "crew-03", "died", "crit", 0, `{}`)}); err != nil {
		t.Fatal(err)
	}
	take(t, ch, 1)
}

// slowRead is a database read during which the operator signs out.
type slowRead struct {
	Source
	gate *liveGate
}

func (s slowRead) After(ctx context.Context, m events.Mark, limit int) ([]events.Event, error) {
	out, err := s.Source.After(ctx, m, limit)
	if len(out) > 0 {
		s.gate.out.Store(true)
	}
	return out, err
}

func TestSignOutDuringAReadSendsNothing(t *testing.T) {
	mem := events.NewMemory()
	g := &liveGate{gate: gate{"owner"}}
	a := NewAPI(slowRead{StoreSource{mem}, g}, NewMemoryViews(), g)
	a.now = func() time.Time { return t0.Add(time.Hour) }
	a.every = 10 * time.Millisecond
	mux := http.NewServeMux()
	a.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail?after=0")
	put(t, mem, ev(0, "crew-03", "died", "crit", 5*time.Second, `{}`))
	select {
	case f, ok := <-ch:
		if ok {
			t.Fatalf("sent after sign-out: %+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the tail stayed open after sign-out")
	}
}

// The batch that ends an outage is stored right after the replay. A tail opened
// during the outage must not start past it.
func TestTailOpenedDuringAnOutageSeesWhatEndsIt(t *testing.T) {
	db := events.NewMemory()
	a, mux, fb := asDeployed(t, db)
	a.every = 100 * time.Millisecond
	if err := fb.Append(context.Background(), []events.Event{ev(0, "crew-01", "online", "ok", 0, `{}`)}); err != nil {
		t.Fatal(err)
	}
	fb.SetPrimary(down{db})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	// Polled too rarely to have looked before the database is back.
	ch := frames(t, srv, "/v1/explorer/tail")
	fb.SetPrimary(db)
	if err := fb.Append(context.Background(), []events.Event{ev(0, "crew-03", "died", "crit", 0, `{}`)}); err != nil {
		t.Fatal(err)
	}
	if got := take(t, ch, 1); got[0].Kind != "died" {
		t.Fatalf("%+v", got)
	}
}

// A tail asked to start far behind, as a page from before a rollout may ask
// with 0, gets the newest rows only and is told to read history again.
func TestTailDoesNotStartFurtherBackThanTheCap(t *testing.T) {
	mem := events.NewMemory()
	_, mux, _ := asDeployed(t, mem)
	es := make([]events.Event, maxBacklog+10)
	for i := range es {
		es[i] = ev(0, "crew-01", "online", "ok", 0, `{}`)
	}
	put(t, mem, es...)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail?after=0")
	select {
	case f := <-ch:
		if !f.Gap || len(f.Events) == 0 || f.Events[0].ID != 11 {
			t.Fatalf("gap=%v events=%d first=%+v", f.Gap, len(f.Events), f.Events[:min(1, len(f.Events))])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing sent")
	}
	if f := <-ch; f.Gap {
		t.Fatal("told twice")
	}
}

// A sign-out ends a tail that has nothing to send.
func TestQuietTailEndsWithTheSession(t *testing.T) {
	g := &liveGate{gate: gate{"owner"}}
	a := NewAPI(StoreSource{events.NewMemory()}, NewMemoryViews(), g)
	a.every = 10 * time.Millisecond
	mux := http.NewServeMux()
	a.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail")
	g.out.Store(true)
	select {
	case f, ok := <-ch:
		if ok {
			t.Fatalf("%+v", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the tail stayed open after sign-out")
	}
}

func TestTailRefusesAHeldIDAsAfter(t *testing.T) {
	_, _, mux := setup(t, "owner")
	// A tail that accepted it would stream until the request ended.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/v1/explorer/tail?after=%d", int64(1)<<52), nil).WithContext(ctx))
	if rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

// unsure is a store that cannot say its newest id the first few times.
type unsure struct {
	Source
	fails *atomic.Int32
}

func (s unsure) LastID(ctx context.Context) (int64, error) {
	if s.fails.Add(-1) >= 0 {
		return 0, errDown
	}
	return s.Source.LastID(ctx)
}

func TestTailAsksAgainForWhereToStart(t *testing.T) {
	mem := events.NewMemory()
	put(t, mem, sample()...)
	fails := &atomic.Int32{}
	fails.Store(2)
	a := NewAPI(unsure{StoreSource{mem}, fails}, NewMemoryViews(), gate{"owner"})
	a.every = 10 * time.Millisecond
	mux := http.NewServeMux()
	a.Mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail")
	for fails.Load() >= 0 {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	put(t, mem, ev(0, "crew-03", "died", "crit", 0, `{}`))
	if got := take(t, ch, 1); got[0].ID != 5 {
		t.Fatalf("%+v", got)
	}
}

// Rows the filter drops still move the tail on, and the client is told how far.
func TestTailMovesPastRowsTheFilterDrops(t *testing.T) {
	mem := events.NewMemory()
	_, mux, _ := asDeployed(t, mem)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail?severity=crit&after=0")
	es := make([]events.Event, 2*tailBatch+5)
	for i := range es {
		es[i] = ev(0, "crew-01", "online", "ok", 0, `{}`)
	}
	put(t, mem, es...)
	select {
	case f := <-ch:
		if len(f.Events) != 0 || f.Head != tailBatch {
			t.Fatalf("%d events, head %d", len(f.Events), f.Head)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no head for a batch the filter dropped")
	}
	put(t, mem, ev(0, "crew-03", "died", "crit", 0, `{}`))
	take(t, ch, 1)
}

// While the database cannot say where it is, a tail hands out no head, whatever
// held rows it sends.
func TestTailHandsOutNoHeadItDoesNotKnow(t *testing.T) {
	db := events.NewMemory()
	_, mux, fb := asDeployed(t, db)
	fb.SetPrimary(down{db})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ch := frames(t, srv, "/v1/explorer/tail")
	if err := fb.Append(context.Background(), []events.Event{ev(0, "crew-03", "died", "crit", 0, `{}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-ch:
		if len(f.Events) != 1 || f.Head != 0 {
			t.Fatalf("%d events, head %d", len(f.Events), f.Head)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing sent")
	}
}

// The client hears of skipped rows even when its filter wants none of those
// that are left, and when none are left at all.
func TestTailSaysItSkippedRowsWithNothingToSend(t *testing.T) {
	for name, prune := range map[string]bool{"filtered out": false, "pruned": true} {
		t.Run(name, func(t *testing.T) {
			mem := events.NewMemory()
			_, mux, _ := asDeployed(t, mem)
			es := make([]events.Event, maxBacklog+10)
			for i := range es {
				es[i] = ev(0, "crew-01", "online", "ok", 0, `{}`)
			}
			put(t, mem, es...)
			if prune {
				if _, err := mem.Prune(context.Background(), t0.Add(time.Hour), 0, false); err != nil {
					t.Fatal(err)
				}
			}
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			select {
			case f := <-frames(t, srv, "/v1/explorer/tail?after=0&severity=crit"):
				if !f.Gap || len(f.Events) != 0 {
					t.Fatalf("gap=%v events=%d", f.Gap, len(f.Events))
				}
			case <-time.After(2 * time.Second):
				t.Fatal("nothing sent")
			}
		})
	}
}
