package prune

import (
	"context"
	"errors"
	"testing"
	"time"
)

// fakeTable deletes up to limit rows per call, and times out when a call asks
// for more than slowAbove rows, as a delete with many indexes does.
type fakeTable struct {
	rows      int
	slowAbove int
	limits    []int
}

func (f *fakeTable) del(ctx context.Context, limit int) (int, error) {
	f.limits = append(f.limits, limit)
	if limit > f.slowAbove {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	n := min(limit, f.rows)
	f.rows -= n
	return n, nil
}

var fast = Limits{Chunk: 1000, MinChunk: 100, Timeout: 20 * time.Millisecond, Budget: 5 * time.Second}

func TestRunClearsMoreThanOneChunk(t *testing.T) {
	f := &fakeTable{rows: 2500, slowAbove: 1 << 30}
	n, err := Run(context.Background(), fast, f.del)
	if err != nil || n != 2500 || f.rows != 0 {
		t.Fatalf("n=%d err=%v left=%d", n, err, f.rows)
	}
}

func TestRunHalvesTheChunkAfterATimeoutAndFinishes(t *testing.T) {
	f := &fakeTable{rows: 2500, slowAbove: 300}
	n, err := Run(context.Background(), fast, f.del)
	if err != nil || n != 2500 || f.rows != 0 {
		t.Fatalf("n=%d err=%v left=%d limits=%v", n, err, f.rows, f.limits)
	}
	if f.limits[0] != 1000 || f.limits[1] != 500 || f.limits[2] != 250 {
		t.Fatalf("limits %v, want 1000, 500, 250 first", f.limits)
	}
}

func TestRunGivesUpAtTheMinimumChunkAndKeepsTheCount(t *testing.T) {
	f := &fakeTable{rows: 2500, slowAbove: 50}
	n, err := Run(context.Background(), fast, f.del)
	if !errors.Is(err, context.DeadlineExceeded) || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if last := f.limits[len(f.limits)-1]; last != 100 {
		t.Fatalf("last chunk %d, want the minimum 100", last)
	}
}

func TestRunStopsWhenTheBudgetRunsOut(t *testing.T) {
	calls := 0
	l := Limits{Chunk: 10, Timeout: time.Second, Budget: 30 * time.Millisecond}
	n, err := Run(context.Background(), l, func(ctx context.Context, limit int) (int, error) {
		calls++
		time.Sleep(10 * time.Millisecond)
		return limit, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || n == 0 || n != calls*10 {
		t.Fatalf("n=%d calls=%d err=%v", n, calls, err)
	}
}

func TestRunDoesNotRetryOtherErrors(t *testing.T) {
	boom := errors.New("boom")
	calls := 0
	n, err := Run(context.Background(), fast, func(context.Context, int) (int, error) {
		calls++
		if calls == 1 {
			return 1000, nil
		}
		return 0, boom
	})
	if !errors.Is(err, boom) || n != 1000 || calls != 2 {
		t.Fatalf("n=%d calls=%d err=%v", n, calls, err)
	}
}

func TestObserverIsNilSafe(t *testing.T) {
	var o Observer
	o.Report("x", 1, nil)
	var got string
	Observer(func(table string, _ int, _ error) { got = table }).Report("crew_event", 0, nil)
	if got != "crew_event" {
		t.Fatal("observer not called")
	}
}

// The timed-out statement can finish on the server while the retry waits, so
// the retry finds nothing; that must not read as a finished table.
func TestRunConfirmsAnEmptyRetryAfterATimeout(t *testing.T) {
	rows := 900
	calls := 0
	n, err := Run(context.Background(), fast, func(ctx context.Context, limit int) (int, error) {
		calls++
		switch calls {
		case 1:
			rows -= 500 // the orphaned delete lands after the client gave up
			<-ctx.Done()
			return 0, ctx.Err()
		case 2:
			return 0, nil // the retry's rows were already gone
		}
		got := min(limit, rows)
		rows -= got
		return got, nil
	})
	if err != nil || rows != 0 || calls < 3 || n != 400 {
		t.Fatalf("n=%d rows=%d calls=%d err=%v", n, rows, calls, err)
	}
}

func TestRunGrowsTheChunkBackAfterAStall(t *testing.T) {
	f := &fakeTable{rows: 10000, slowAbove: 1 << 30}
	stalled := false
	var limits []int
	n, err := Run(context.Background(), fast, func(ctx context.Context, limit int) (int, error) {
		limits = append(limits, limit)
		if !stalled {
			stalled = true
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return f.del(ctx, limit)
	})
	if err != nil || n != 10000 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if limits[0] != 1000 || limits[1] != 500 || limits[2] != 1000 {
		t.Fatalf("limits %v, want 1000, 500, 1000", limits)
	}
}
