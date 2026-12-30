package chestgate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	if longest := answer + endTries*requestTimeout; leaseMargin <= longest {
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
