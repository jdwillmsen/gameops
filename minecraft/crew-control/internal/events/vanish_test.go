package events

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgxpool"
)

// wire sits between a client and the database. Once armed it passes on that
// many more of the client's bytes and then nothing either way, leaving the
// database's side open: a client whose node died.
type wire struct {
	mu     sync.Mutex
	left   int // client bytes still passed on, while armed
	armed  bool
	gone   bool
	passed int
	conns  []net.Conn
}

func (w *wire) arm(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.armed, w.left, w.passed = true, n, 0
}

// take returns how much of a read of n client bytes goes through.
func (w *wire) take(n int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.armed {
		if n >= w.left {
			n, w.gone = w.left, true
		}
		w.left -= n
	}
	w.passed += n
	return n
}

func (w *wire) lost() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gone
}

func (w *wire) sent() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.passed
}

func through(t *testing.T, dsn string) (*Postgres, *wire) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	upstream := u.Host
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", upstream)
			if err != nil {
				c.Close()
				continue
			}
			w.mu.Lock()
			w.conns = append(w.conns, c, s)
			w.mu.Unlock()
			go func() {
				buf := make([]byte, 64<<10)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = s.Write(buf[:w.take(n)])
					}
					if err != nil {
						return
					}
				}
			}()
			go func() {
				buf := make([]byte, 64<<10)
				for {
					n, err := s.Read(buf)
					if n > 0 && !w.lost() {
						_, _ = c.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	u.Host = l.Addr().String()
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		l.Close()
		w.mu.Lock()
		for _, c := range w.conns {
			_ = c.(io.Closer).Close()
		}
		w.mu.Unlock()
		pool.Close()
	})
	return NewPostgres(pool), w
}

// Wherever in an append the client disappears, the next writer must not find
// the lock still held: the database would keep it until TCP gave up on the
// connection, hours later.
func TestAClientThatVanishesLeavesNoLockBehind(t *testing.T) {
	p := pgStore(t)
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	defer func(q, l time.Duration) { queryTimeout, lockWait = q, l }(queryTimeout, lockWait)
	queryTimeout, lockWait = 500*time.Millisecond, 250*time.Millisecond
	// A failed task makes the append read and link as well as insert.
	batch := []Event{{Unit: "crew-01", At: time.Now(), Kind: "task_failed", Severity: SevWarn}}

	dial := func() (*Postgres, *wire) {
		q, w := through(t, dsn)
		if err := q.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
		return q, w
	}
	q, w := dial()
	w.arm(1 << 30)
	if err := q.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	total := w.sent()

	for i := 0; i <= 20; i++ {
		cut := total * i / 20
		q, w := dial()
		w.arm(cut)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = q.Append(context.Background(), batch)
		}()
		select {
		case <-done:
		case <-time.After(3 * queryTimeout):
			t.Fatalf("cut at %d of %d bytes: the append never returned", cut, total)
		}
		if err := p.Append(ctx, batch); err != nil {
			t.Fatalf("cut at %d of %d bytes: the next append failed: %v", cut, total, err)
		}
	}
}

// A whole outage's backlog is replayed in one append, inside the same budget
// as any other, and every column has to survive being quoted into its text.
func TestAppendQuotesValuesAndTakesABacklog(t *testing.T) {
	p := pgStore(t)
	id, ms := uuid.New(), 7
	odd := Event{Unit: `crew-01'); DROP TABLE x; --`, At: time.Now().UTC().Truncate(time.Microsecond), Kind: "died", Severity: SevWarn,
		TaskID: &id, Pos: &Pos{X: -1.5, Y: 64, Z: 3e7}, Payload: []byte(`{"text":"a \\ b ' $1 ; é"}`),
		ReasonCode: "other", DurationMS: &ms, SessionID: "s'1"}
	if err := p.Append(ctx, []Event{odd}); err != nil {
		t.Fatal(err)
	}
	got, err := p.After(ctx, Mark{}, 1)
	if err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	g := got[0]
	var text struct{ Text string }
	if err := json.Unmarshal(g.Payload, &text); err != nil || text.Text != `a \ b ' $1 ; é` {
		t.Fatalf("%s %v", g.Payload, err)
	}
	if g.Unit != odd.Unit || !g.At.Equal(odd.At) || *g.TaskID != id || g.JobID != nil || *g.Pos != *odd.Pos ||
		*g.DurationMS != ms || g.Attempt != nil || g.SessionID != odd.SessionID || g.ReasonCode != "other" {
		t.Fatalf("%+v", g)
	}
	backlog := make([]Event, fallbackCap)
	for i := range backlog {
		backlog[i] = odd
	}
	start := time.Now()
	if err := p.Append(ctx, backlog); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d events in %v", len(backlog), time.Since(start))
}

// An old row is not linked again: only those past where the batch began.
func TestCauseLinkStartsAtTheBatch(t *testing.T) {
	p := pgStore(t)
	now := time.Now()
	at := func(kind string, ago time.Duration) []Event {
		return []Event{{Unit: "crew-01", At: now.Add(-ago), Kind: kind, Severity: SevWarn}}
	}
	for _, ev := range [][]Event{at("task_failed", time.Second), at("died", 2*time.Second), at("task_failed", 0)} {
		if err := p.Append(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	got, err := p.After(ctx, Mark{}, 10)
	if err != nil || len(got) != 3 {
		t.Fatal(err)
	}
	if got[0].CauseRef != nil || got[2].CauseRef == nil || *got[2].CauseRef != got[1].ID {
		t.Fatalf("cause refs %v %v", got[0].CauseRef, got[2].CauseRef)
	}
}
