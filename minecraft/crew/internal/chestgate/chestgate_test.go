package chestgate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

type quiet struct{}

func (quiet) Info(string, map[string]any)  {}
func (quiet) Error(string, map[string]any) {}

func clientFor(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := New(u, "crew-01", "token", nil, quiet{})
	c.busyWait, c.busyEvery = 100*time.Millisecond, time.Millisecond
	return c
}

func answer(t *testing.T, v Visit) (State, error) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if st, _, err := v.Poll(); st != Pending {
			return st, err
		}
	}
	t.Fatal("no answer")
	return Pending, nil
}

func say(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// Only an answer that says no claim can exist lets a unit work a chest as
// ever; every failure to find out holds it back.
func TestWhatEachAnswerMeans(t *testing.T) {
	for name, c := range map[string]struct {
		h    http.HandlerFunc
		want State
	}{
		"an old crew-control":  {say(404, "404 page not found"), Off},
		"no tables yet":        {say(200, `{"protection":"off"}`), Off},
		"granted":              {say(200, `{"protection":"on","ttl_s":90,"visit":"v"}`), Granted},
		"a database away":      {say(503, "claims unavailable"), Unknown},
		"a refused token":      {say(401, ""), Unknown},
		"a server error":       {say(500, ""), Unknown},
		"an answer cut short":  {say(200, `{"protection":`), Unknown},
		"an empty answer":      {say(200, `{}`), Unknown},
		"a grant with no time": {say(200, `{"protection":"on","visit":"v"}`), Unknown},
		"a grant with no id":   {say(200, `{"protection":"on","ttl_s":90}`), Unknown},
		"a chest kept busy":    {say(200, `{"protection":"on","busy":true,"ttl_s":90}`), Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := answer(t, clientFor(t, c.h).Visit(chestclaim.Pos{}))
			if st != c.want || (c.want == Unknown) != errors.Is(err, ErrUnknown) {
				t.Fatalf("state %d, err %v; want state %d", st, err, c.want)
			}
		})
	}
}

func TestAnUnreachableControllerIsUnknown(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:1")
	st, err := answer(t, New(u, "crew-01", "token", nil, quiet{}).Visit(chestclaim.Pos{}))
	if st != Unknown || !errors.Is(err, ErrUnknown) {
		t.Fatalf("state %d, err %v", st, err)
	}
}

func TestAGrantLapsesBeforeTheLeaseDoes(t *testing.T) {
	c := clientFor(t, say(200, `{"protection":"on","ttl_s":90,"visit":"v"}`))
	var later atomic.Int64
	start := time.Now()
	c.now = func() time.Time { return start.Add(time.Duration(later.Load())) }
	v := c.Visit(chestclaim.Pos{})
	answer(t, v)
	if v.Lapsed() {
		t.Fatal("lapsed at once")
	}
	later.Store(int64(90*time.Second - leaseMargin))
	if !v.Lapsed() {
		t.Fatal("still good when the lease is nearly over")
	}
}

// A report still on its way must not arrive after the next lease is taken.
func TestTheNextVisitWaitsForTheLastReport(t *testing.T) {
	var order []string
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/units/crew-01/chest/end" {
			time.Sleep(50 * time.Millisecond)
		}
		<-mu
		order = append(order, r.URL.Path[len("/v1/units/crew-01/chest/"):])
		mu <- struct{}{}
		_, _ = w.Write([]byte(`{"protection":"on","ttl_s":90,"visit":"v"}`))
	})
	v := c.Visit(chestclaim.Pos{})
	answer(t, v)
	v.End(Usage{})
	v.End(Usage{})
	answer(t, c.Visit(chestclaim.Pos{}))
	<-mu
	if len(order) != 3 || order[1] != "end" || order[2] != "begin" {
		t.Fatalf("calls %v, want begin end begin", order)
	}
}

// A take asked for just before the grant lapses may be answered this much
// later, and reported after that, all of which must fit inside the lease.
func TestTheMarginCoversTheLongestTakeAndItsReport(t *testing.T) {
	const answer = 15 * time.Second
	// Two tries of the report, the second should the first go unanswered.
	if longest := answer + 2*requestTimeout; leaseMargin <= longest {
		t.Fatalf("margin %v, want more than %v", leaseMargin, longest)
	}
}

// A route that says it is there and does not know the unit is not a route that
// is missing.
func TestAMarkedNotFoundIsUnknown(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(chestclaim.RouteHeader, "1")
		w.WriteHeader(http.StatusNotFound)
	})
	st, err := answer(t, c.Visit(chestclaim.Pos{}))
	if st != Unknown || !errors.Is(err, ErrUnknown) {
		t.Fatalf("state %d, err %v", st, err)
	}
}

// Keeping nothing is said, not left out, so that old claims are given up.
func TestDeclareSaysAnEmptyListOfWhatIsKept(t *testing.T) {
	got := make(chan string, 1)
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.URL.Path + " " + string(b)
		_, _ = w.Write([]byte(`{"protection":"on"}`))
	})
	c.Declare(context.Background())
	if said := <-got; said != `/v1/units/crew-01/chest/keep {"keep":{}}` {
		t.Fatal(said)
	}
}

// A report still being retried holds up its own chest and no other: a unit
// goes on to work, and eat, elsewhere.
func TestAReportBeingRetriedDoesNotHoldUpAnotherChest(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/units/crew-01/chest/end" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"protection":"on","ttl_s":90,"visit":"v"}`))
	})
	c.busyEvery = time.Second
	v := c.Visit(chestclaim.Pos{X: 1})
	answer(t, v)
	v.End(Usage{})
	start := time.Now()
	answer(t, c.Visit(chestclaim.Pos{X: 2}))
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("another chest waited %v", took)
	}
}

// Asking again gets the same answer to a refusal, and a unit shutting down has
// no use for one.
func TestAReportStopsOnARefusalAndOnShutdown(t *testing.T) {
	for name, c := range map[string]struct {
		status   int
		shutdown bool
		atMost   int32
	}{
		"refused":       {http.StatusForbidden, false, 1},
		"not found":     {http.StatusNotFound, false, 1},
		"shutting down": {http.StatusServiceUnavailable, true, 2},
		"unavailable":   {http.StatusServiceUnavailable, false, 1000},
	} {
		t.Run(name, func(t *testing.T) {
			var ends atomic.Int32
			client := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/units/crew-01/chest/end" {
					ends.Add(1)
					w.WriteHeader(c.status)
					return
				}
				_, _ = w.Write([]byte(`{"protection":"on","ttl_s":90,"visit":"v"}`))
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client.Until(ctx)
			v := client.Visit(chestclaim.Pos{})
			answer(t, v)
			v.End(Usage{})
			if c.shutdown {
				for ends.Load() == 0 {
					time.Sleep(time.Millisecond)
				}
				cancel()
			}
			time.Sleep(200 * time.Millisecond)
			before := ends.Load()
			time.Sleep(200 * time.Millisecond)
			stopped := ends.Load() == before
			if c.atMost == 1000 {
				if stopped || before < 2 {
					t.Fatalf("%d tries and stopped=%v, want it still trying", before, stopped)
				}
				return
			}
			if !stopped || before < 1 || before > c.atMost+1 {
				t.Fatalf("%d tries, stopped=%v", before, stopped)
			}
		})
	}
}

// Retries end with the lease: nothing sent later would be applied.
func TestAReportIsNotRetriedPastTheLease(t *testing.T) {
	var ends atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/units/crew-01/chest/end" {
			ends.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"protection":"on","ttl_s":1,"visit":"v"}`))
	})
	c.busyEvery = 50 * time.Millisecond
	v := c.Visit(chestclaim.Pos{})
	answer(t, v)
	v.End(Usage{})
	time.Sleep(1500 * time.Millisecond)
	before := ends.Load()
	time.Sleep(200 * time.Millisecond)
	if after := ends.Load(); before < 2 || after != before {
		t.Fatalf("%d then %d tries", before, after)
	}
}

// A visit given up while its request is still on the way must not have that
// request arrive after the next visit's and take the chest back.
func TestALateRequestDoesNotReplaceTheNextVisitsTurn(t *testing.T) {
	claims := chestclaim.NewMemory()
	h := &chestclaim.Handler{
		Store: func() chestclaim.Store { return claims },
		World: func(string) (string, bool) { return "crew-lab", true },
		Gone:  func(string) []string { return nil },
		Now:   time.Now,
	}
	var begins atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/end") {
			h.End(w, r, "crew-01")
			return
		}
		if begins.Add(1) == 1 {
			time.Sleep(200 * time.Millisecond)
		}
		h.Begin(w, r, "crew-01")
	})
	c.keep = map[string]int{"coal": 16}
	chest := chestclaim.Pos{X: 1, Y: 64, Z: 1}
	given := c.Visit(chest)
	for begins.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	given.End(Usage{})
	next := c.Visit(chest)
	answer(t, next)
	// Past the slow request's arrival.
	time.Sleep(300 * time.Millisecond)
	next.End(Usage{Found: map[string]int{}, Stored: map[string]int{"coal": 16}})

	other := chestclaim.Visit{World: "crew-lab", Chest: chest, Unit: "other"}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		g, err := claims.Begin(context.Background(), other, time.Now(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !g.Busy && g.Floor["coal"] == 16 {
			return
		}
		if !g.Busy {
			_ = claims.End(context.Background(), other, time.Now(), nil, chestclaim.Report{Visit: g.Visit})
		}
		if time.Now().After(end) {
			t.Fatalf("protected %d of what was stored, want 16", g.Floor["coal"])
		}
	}
}

// A visit dropped without End, as a death does, must not hold the next one
// for the busy wait of every request queued ahead of it.
func TestADroppedVisitDoesNotHoldUpTheNext(t *testing.T) {
	c := clientFor(t, say(200, `{"protection":"on","busy":true,"ttl_s":90}`))
	c.busyWait, c.busyEvery = 300*time.Millisecond, 20*time.Millisecond
	for range 3 {
		_ = c.Visit(chestclaim.Pos{})
	}
	time.Sleep(30 * time.Millisecond)
	c.Abandon()
	start := time.Now()
	if st, err := answer(t, c.Visit(chestclaim.Pos{})); st != Unknown {
		t.Fatalf("state %d, err %v", st, err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("the next visit waited %v", took)
	}
}

// A chest that is gone stays gone through a death or a lost session, so giving
// the open visits up must not lose the report that ends its claims.
func TestAbandonDoesNotDropAGoneChest(t *testing.T) {
	var free atomic.Bool
	var ends atomic.Int32
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/end") {
			ends.Add(1)
		}
		if !free.Load() {
			_, _ = w.Write([]byte(`{"protection":"on","busy":true,"ttl_s":90}`))
			return
		}
		_, _ = w.Write([]byte(`{"protection":"on","ttl_s":90,"visit":"v"}`))
	})
	c.busyWait, c.busyEvery = 5*time.Second, 20*time.Millisecond
	c.Gone(chestclaim.Pos{})
	time.Sleep(30 * time.Millisecond)
	c.Abandon()
	free.Store(true)
	for end := time.Now().Add(500 * time.Millisecond); ends.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the gone chest was never reported")
		}
	}
}
