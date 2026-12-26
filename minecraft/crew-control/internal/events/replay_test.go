package events

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// picky is a database that stores everything except what refuse says, and
// remembers how it was asked.
type picky struct {
	*Memory
	refuse  func([]Event) error
	slow    time.Duration

	smallest, largest, largestBytes, cutOff int
}

func (p *picky) Append(ctx context.Context, ev []Event) error {
	if p.refuse != nil {
		if err := p.refuse(ev); err != nil {
			return err
		}
	}
	select {
	case <-time.After(p.slow):
	case <-ctx.Done():
		p.cutOff++
		return ctx.Err()
	}
	bytes := 0
	for _, e := range ev {
		bytes += size(e)
	}
	if p.smallest == 0 || len(ev) < p.smallest {
		p.smallest = len(ev)
	}
	p.largest, p.largestBytes = max(p.largest, len(ev)), max(p.largestBytes, bytes)
	return p.Memory.Append(ctx, ev)
}

func numbered(from, n int) []Event {
	out := make([]Event, n)
	for i := range out {
		out[i] = Event{Unit: fmt.Sprintf("crew-%06d", from+i), At: time.Now(), Kind: "online", Severity: SevOK}
	}
	return out
}

func units(t *testing.T, s IDReader) []string {
	t.Helper()
	got, err := s.After(ctx, Mark{}, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(got))
	for i, e := range got {
		out[i] = e.Unit
	}
	return out
}

// held is a fallback whose database has been down for these events.
func held(t *testing.T, ev []Event) *Fallback {
	t.Helper()
	f := newFallback()
	f.SetPrimary(failing{errors.New("down")})
	if err := f.Append(ctx, ev); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReplayGoesInChunksInOrder(t *testing.T) {
	f := held(t, numbered(0, 3*replayChunk+7))
	db := &picky{Memory: NewMemory()}
	f.SetPrimary(db)
	if err := f.Append(ctx, numbered(9000, 1)); err != nil {
		t.Fatal(err)
	}
	got := units(t, db)
	if db.largest > replayChunk || len(got) != 3*replayChunk+8 || got[0] != "crew-000000" || got[len(got)-1] != "crew-009000" {
		t.Fatalf("largest %d, stored %d", db.largest, len(got))
	}
	for i := range 3*replayChunk + 7 {
		if got[i] != fmt.Sprintf("crew-%06d", i) {
			t.Fatalf("position %d holds %s", i, got[i])
		}
	}
}

// A slow database must not hold up whoever is posting: the call gives up on the
// backlog in time, and what it was given waits its turn behind it.
func TestReplayIsBoundedPerCall(t *testing.T) {
	defer func(d time.Duration) { replayBudget = d }(replayBudget)
	replayBudget = 200 * time.Millisecond
	f := held(t, numbered(0, 10*replayChunk))
	db := &picky{Memory: NewMemory(), slow: 60 * time.Millisecond}
	f.SetPrimary(db)
	start := time.Now()
	if err := f.Append(ctx, numbered(9000, 1)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("the call took %v", d)
	}
	if n := len(units(t, db)); n == 0 || n >= 10*replayChunk || !f.Degraded() {
		t.Fatalf("stored %d, degraded=%v", n, f.Degraded())
	}
	db.slow = 0
	for range 10 {
		if err := f.Append(ctx, numbered(9001, 1)); err != nil {
			t.Fatal(err)
		}
	}
	got := units(t, db)
	if len(got) != 10*replayChunk+11 || got[10*replayChunk] != "crew-009000" || f.Degraded() || f.Lost() != 0 {
		t.Fatalf("stored %d, lost %d, degraded=%v", len(got), f.Lost(), f.Degraded())
	}
}

// One event the database will never take goes, alone, whatever it answers.
func TestOneBadEventDoesNotBlockTheQueue(t *testing.T) {
	for _, code := range []string{"22021", "08P01", "54000", "XX000"} {
		t.Run(code, func(t *testing.T) {
			f := held(t, numbered(0, 20))
			db := &picky{Memory: NewMemory(), refuse: func(ev []Event) error {
				for _, e := range ev {
					if e.Unit == "crew-000007" {
						return &pgconn.PgError{Code: code}
					}
				}
				return nil
			}}
			f.SetPrimary(db)
			for i := range 6 {
				if err := f.Append(ctx, numbered(100+i, 1)); err != nil {
					t.Fatal(err)
				}
			}
			got := units(t, db)
			if len(got) != 25 || f.Lost() != 1 || f.Degraded() || strings.Contains(strings.Join(got, " "), "crew-000007") {
				t.Fatalf("stored %d, lost %d, degraded=%v", len(got), f.Lost(), f.Degraded())
			}
		})
	}
}

// The database can come back between refusing the oldest event and taking the
// one that was meant to show it was the event's fault.
func TestADatabaseThatComesBackMidwayCostsNoEvents(t *testing.T) {
	f := held(t, numbered(0, 20))
	back := false
	db := &picky{Memory: NewMemory(), refuse: func(ev []Event) error {
		if back {
			return nil
		}
		back = len(ev) == 1 && ev[0].Unit == "crew-000000"
		return &pgconn.PgError{Code: "57P03"}
	}}
	f.SetPrimary(db)
	for i := range 4 {
		if err := f.Append(ctx, numbered(100+i, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(units(t, db)); !back || n != 24 || f.Lost() != 0 || f.Degraded() {
		t.Fatalf("stored %d, lost %d, degraded=%v", n, f.Lost(), f.Degraded())
	}
}

// The newest event can be as bad as the oldest, so older ones are tried too.
func TestABadNewestEventDoesNotHideABadOldestOne(t *testing.T) {
	ev := numbered(0, 20)
	ev[0].Unit = "bad-oldest"
	f := held(t, ev)
	db := &picky{Memory: NewMemory(), refuse: func(ev []Event) error {
		for _, e := range ev {
			if strings.HasPrefix(e.Unit, "bad") {
				return &pgconn.PgError{Code: "XX000"}
			}
		}
		return nil
	}}
	f.SetPrimary(db)
	for range 6 {
		if err := f.Append(ctx, []Event{{Unit: "bad-newest", At: time.Now(), Kind: "online", Severity: SevOK}}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(units(t, db)); n != 19 {
		t.Fatalf("stored %d of 19 good events", n)
	}
}

// Only failures in a row count against the database taking a whole piece.
func TestAStoredPieceForgetsEarlierFailures(t *testing.T) {
	f := held(t, numbered(0, 2*replayChunk))
	calls := 0
	db := &picky{Memory: NewMemory(), refuse: func([]Event) error {
		calls++
		if calls == 3 || calls > 5 {
			return nil
		}
		return errors.New("gone")
	}}
	f.SetPrimary(db)
	for i := range 5 {
		if err := f.Append(ctx, numbered(100+2*i, 2)); err != nil {
			t.Fatal(err)
		}
	}
	if f.Degraded() || db.smallest < 2 {
		t.Fatalf("degraded=%v, smallest write %d", f.Degraded(), db.smallest)
	}
}

func TestReplayPiecesAreBoundedByBytes(t *testing.T) {
	big := numbered(0, 8)
	for i := range big {
		big[i].Payload = []byte(`"` + strings.Repeat("x", 400<<10) + `"`)
	}
	f := held(t, big)
	db := &picky{Memory: NewMemory()}
	f.SetPrimary(db)
	if err := f.Append(ctx, numbered(9000, 1)); err != nil {
		t.Fatal(err)
	}
	if n := len(units(t, db)); n != 9 || db.largestBytes > replayChunkBytes {
		t.Fatalf("stored %d, largest write %d bytes", n, db.largestBytes)
	}
}

func TestNoPieceIsStartedThatTheBudgetWouldCutOff(t *testing.T) {
	defer func(d time.Duration) { replayBudget = d }(replayBudget)
	replayBudget = time.Second
	f := held(t, numbered(0, 8*replayChunk))
	db := &picky{Memory: NewMemory(), slow: 300 * time.Millisecond}
	f.SetPrimary(db)
	if err := f.Append(ctx, numbered(9000, 1)); err != nil {
		t.Fatal(err)
	}
	if db.cutOff != 0 || !f.Degraded() {
		t.Fatalf("%d writes cut off, degraded=%v", db.cutOff, f.Degraded())
	}
}

func TestADatabaseThatHangsIsGivenUpOn(t *testing.T) {
	defer func(d time.Duration) { replayBudget = d }(replayBudget)
	replayBudget = 100 * time.Millisecond
	f := held(t, numbered(0, 20))
	f.SetPrimary(&picky{Memory: NewMemory(), slow: time.Hour})
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := f.Append(bounded, numbered(100, 1)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the call took %v", d)
	}
}

// A database that takes nothing is not a reason to drop anything.
func TestADatabaseThatTakesNothingCostsNoEvents(t *testing.T) {
	f := held(t, numbered(0, 20))
	f.SetPrimary(failing{&pgconn.PgError{Code: "25006"}})
	for i := range 20 {
		if err := f.Append(ctx, numbered(100+i, 1)); err != nil {
			t.Fatal(err)
		}
	}
	db := &picky{Memory: NewMemory()}
	f.SetPrimary(db)
	if err := f.Append(ctx, numbered(200, 1)); err != nil {
		t.Fatal(err)
	}
	if n := len(units(t, db)); n != 41 || f.Lost() != 0 {
		t.Fatalf("stored %d, lost %d", n, f.Lost())
	}
}

func TestHeldEventsAreCappedByBytesToo(t *testing.T) {
	big := numbered(0, 100)
	for i := range big {
		big[i].Payload = []byte(`"` + strings.Repeat("x", 1<<20) + `"`)
	}
	f := held(t, big)
	got := units(t, f.mem)
	if len(got) >= 100 || len(got) == 0 || len(got)<<20 > fallbackBytes || got[len(got)-1] != "crew-000099" {
		t.Fatalf("holds %d", len(got))
	}
}

// The server has 128Mi. Writing a full backlog back must not need much more
// than holding it did.
func TestReplayingAFullBacklogStaysSmall(t *testing.T) {
	p := pgStore(t)
	full := numbered(0, fallbackCap)
	for i := range full {
		full[i].Payload = []byte(fmt.Sprintf(`{"reason_text":%q}`, strings.Repeat("'", 500)))
	}
	f := held(t, full)
	full = nil
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base, peak := m.HeapAlloc, m.HeapAlloc
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapAlloc)
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	f.SetPrimary(p)
	for i := 0; f.Degraded() && i < 50; i++ {
		if err := f.Append(ctx, numbered(90000+i, 1)); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	<-done
	grew := int64(peak) - int64(base)
	t.Logf("held %d MiB, grew %d MiB while writing %d back", base>>20, grew>>20, f.Replayed())
	if f.Degraded() || grew > 24<<20 {
		t.Fatalf("degraded=%v, the heap grew %d MiB", f.Degraded(), grew>>20)
	}
}
