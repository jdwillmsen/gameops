package operators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const steve, alex = "2535412345678901", "2535412345678902"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type fakeBridge struct {
	mu    sync.Mutex
	perms map[string]string
	err   error
	asked int
}

// Permissions fails on a done context, as an HTTP request would.
func (f *fakeBridge) Permissions(ctx context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.perms, f.err
}

func (f *fakeBridge) set(perms map[string]string, err error) {
	f.mu.Lock()
	f.perms, f.err = perms, err
	f.mu.Unlock()
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func open(t *testing.T, b *fakeBridge, c *clock) (*List, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "operators.json")
	l, err := Open(path, b, c.now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	return l, path
}

func TestList_OnlyTheLiteralOperatorIsAnAdmin(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	for level, want := range map[string]bool{
		"operator": true, "member": false, "visitor": false, "": false,
		"Operator": false, "OPERATOR": false, " operator": false, "operator ": false, "admin": false,
	} {
		b := &fakeBridge{perms: map[string]string{steve: level}}
		l, _ := open(t, b, c)
		if got, src := l.IsOperator(t.Context(), steve); got != want || src != Live {
			t.Errorf("level %q: admin %v from %s, want %v from live", level, got, src, want)
		}
	}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, c)
	if got, _ := l.IsOperator(t.Context(), alex); got {
		t.Error("an XUID absent from the list is an admin")
	}
}

func TestList_AsksTheBridgeAtMostOnceInTenSeconds(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, c)
	for range 5 {
		l.IsOperator(t.Context(), steve)
	}
	if b.asked != 1 {
		t.Fatalf("asked %d times within the cache, want 1", b.asked)
	}
	b.set(map[string]string{steve: "member"}, nil)
	c.add(CacheFor)
	if got, _ := l.IsOperator(t.Context(), steve); got {
		t.Error("a demotion is not seen once the cache has run out")
	}
}

func TestList_FallsBackToLastKnownGoodForADayFromConfirmation(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, path := open(t, b, c)
	l.Refresh(t.Context())

	for name, failure := range map[string]error{"unreachable": errors.New("dial tcp: refused"), "file deleted": ErrNoFile} {
		b.set(nil, failure)
		c.add(CacheFor)
		if got, src := l.IsOperator(t.Context(), steve); !got || src != LastKnownGood {
			t.Errorf("%s within the window: admin %v from %s", name, got, src)
		}
	}
	// A list unchanged for days is still confirmed within the hour while
	// lookups succeed, so the window runs from the last success.
	b.set(map[string]string{steve: "operator"}, nil)
	for range 30 {
		c.add(ConfirmEvery)
		l.Refresh(t.Context())
	}
	b.set(nil, errors.New("bridge down"))
	c.add(23 * time.Hour)
	if got, src := l.IsOperator(t.Context(), steve); !got || src != LastKnownGood {
		t.Errorf("an unchanged list confirmed an hour before the outage, 23 h in: admin %v from %s", got, src)
	}
	c.add(2 * time.Hour)
	if got, src := l.IsOperator(t.Context(), steve); got || src != None {
		t.Errorf("past the window: admin %v from %s, want nobody", got, src)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "member") || strings.Contains(string(raw), "gamertag") || !strings.Contains(string(raw), steve) {
		t.Errorf("the file holds more than the operators' XUIDs and the time: %s", raw)
	}
}

func TestList_RewritesTheSetOnlyWhenItChangesAndTheTimeHourly(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, path := open(t, b, c)
	l.Refresh(t.Context())
	first, _ := os.Stat(path)

	c.add(10 * time.Minute)
	l.Refresh(t.Context())
	if again, _ := os.Stat(path); !again.ModTime().Equal(first.ModTime()) {
		t.Error("an unchanged set was rewritten within the hour")
	}
	c.add(ConfirmEvery)
	l.Refresh(t.Context())
	if read(t, path).ConfirmedAt.Before(c.now().Add(-time.Minute)) {
		t.Error("confirmedAt was not moved on after an hour of successful lookups")
	}
	b.set(map[string]string{steve: "operator", alex: "operator"}, nil)
	l.Refresh(t.Context())
	if got := read(t, path).XUIDs; len(got) != 2 {
		t.Errorf("a changed set was not written: %v", got)
	}
}

func TestList_StartupLookupSetsTheGauge(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator", alex: "member"}}
	l, path := open(t, b, c)
	l.Refresh(t.Context())
	if got := testutil.ToFloat64(metricOperators); got != 1 {
		t.Errorf("gauge after a live lookup = %v, want 1", got)
	}

	// The map restarts with the bridge down: the gauge comes from the file.
	b.set(nil, errors.New("down"))
	again, err := Open(path, b, c.now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	if src := again.Refresh(t.Context()); src != LastKnownGood || testutil.ToFloat64(metricOperators) != 1 {
		t.Errorf("restart with the bridge down: source %s, gauge %v", src, testutil.ToFloat64(metricOperators))
	}
	c.add(Window + time.Minute)
	if src := again.Refresh(t.Context()); src != None || testutil.ToFloat64(metricOperators) != 0 {
		t.Errorf("past the window: source %s, gauge %v", src, testutil.ToFloat64(metricOperators))
	}
}

// Declared on a vector nobody else has touched, so that a result left out
// of declareLookups shows as a missing series.
func TestList_EveryLookupResultIsDeclared(t *testing.T) {
	v := newLookups(promauto.With(nil))
	declareLookups(v)
	if n := testutil.CollectAndCount(v); n != 3 {
		t.Errorf("%d lookup series declared, want live, last_known_good and none", n)
	}
}

// Many requests arriving once the cache has run out ask the bridge once.
func TestList_ConcurrentRequestsShareOneLookup(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, c)
	l.Refresh(t.Context())
	c.add(CacheFor)
	before := b.asked
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); l.IsOperator(t.Context(), steve) }()
	}
	wg.Wait()
	if got := b.asked - before; got != 1 {
		t.Errorf("20 requests after the cache ran out asked the bridge %d times, want 1", got)
	}
}

func read(t *testing.T, path string) file {
	t.Helper()
	f, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The lookup is shared by every request waiting on it, so one caller going
// away must not make it fail for the rest.
func TestList_ACancelledCallerStillGetsTheLiveList(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, c)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, src := l.IsOperator(ctx, steve); !got || src != Live {
		t.Errorf("a cancelled caller with the bridge up: admin %v from %s, want true from live", got, src)
	}
}

func TestClassOf_ACancelledLookupIsNotUnreachable(t *testing.T) {
	for err, want := range map[error]string{
		context.Canceled:                        "cancelled",
		context.DeadlineExceeded:                "timeout",
		ErrNoFile:                               "no_file",
		errors.New("dial tcp: refused"):         "unreachable",
		fmt.Errorf("get: %w", context.Canceled): "cancelled",
	} {
		if got := classOf(err); got != want {
			t.Errorf("classOf(%v) = %q, want %q", err, got, want)
		}
	}
}

// A confirmedAt ahead of the clock, from a clock stepped back or a file
// written by hand, would otherwise keep a stale set alive past its day.
func TestList_AConfirmationInTheFutureIsNotTrusted(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	path := filepath.Join(t.TempDir(), "operators.json")
	raw, _ := json.Marshal(file{XUIDs: []string{steve}, ConfirmedAt: c.now().Add(time.Hour).UTC()})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &fakeBridge{err: errors.New("bridge down")}
	l, err := Open(path, b, c.now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	if got, src := l.IsOperator(t.Context(), steve); got || src != None {
		t.Errorf("confirmedAt an hour ahead, bridge down: admin %v from %s, want nobody", got, src)
	}

	// With the bridge back, the same unchanged set is confirmed afresh.
	b.set(map[string]string{steve: "operator"}, nil)
	l.Refresh(t.Context())
	if got := read(t, path).ConfirmedAt; !got.Equal(c.now().UTC()) {
		t.Errorf("an unchanged set with confirmedAt in the future was not rewritten: confirmedAt %s, now %s", got, c.now().UTC())
	}
}

func TestOpen_ADamagedFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operators.json")
	if err := os.WriteFile(path, []byte(`{"xuids":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := Open(path, &fakeBridge{}, time.Now, quiet()); err == nil || l != nil {
		t.Errorf("Open = %v, %v, want an error and no list", l, err)
	}
}

func TestList_AListThatCouldNotBeSavedIsNotTrustedLater(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	dir := filepath.Join(t.TempDir(), "sub")
	l, err := Open(filepath.Join(dir, "operators.json"), b, c.now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	// A file where the folder should be: the list can be read, not saved.
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if got, src := l.IsOperator(t.Context(), steve); !got || src != Live {
		t.Errorf("while the bridge answers: admin %v from %s, want true from %s", got, src, Live)
	}
	b.set(nil, errors.New("bridge down"))
	c.add(CacheFor)
	if got, src := l.IsOperator(t.Context(), steve); got || src != None {
		t.Errorf("after the bridge went away: admin %v from %s, want nobody", got, src)
	}
}

func TestList_SourceFollowsTheLastLookup(t *testing.T) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, c)
	if got := l.Source(); got != None {
		t.Errorf("before any lookup: %s, want %s", got, None)
	}
	lookup := func(when string, want Source) {
		t.Helper()
		if got := l.Refresh(t.Context()); got != want || l.Source() != want {
			t.Errorf("%s: Refresh %s, Source %s, want %s", when, got, l.Source(), want)
		}
	}
	lookup("bridge up", Live)
	b.set(nil, errors.New("bridge down"))
	lookup("bridge down", LastKnownGood)
	c.add(Window)
	lookup("a day later", None)
}

func TestList_RunLooksUpAtOnceAndStopsWithItsContext(t *testing.T) {
	b := &fakeBridge{perms: map[string]string{steve: "operator"}}
	l, _ := open(t, b, &clock{t: time.Unix(1_790_000_000, 0)})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		l.Run(ctx)
		close(done)
	}()
	for start := time.Now(); l.Source() != Live; time.Sleep(time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			t.Fatal("Run did not look the list up on start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run outlived its context")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.asked != 1 {
		t.Errorf("the bridge was asked %d times, want 1", b.asked)
	}
}
