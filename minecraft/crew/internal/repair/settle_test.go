package repair_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

// lag drives a Settler against a server whose log holds lines at known times.
type lag struct {
	server time.Time     // the server's clock
	skew   time.Duration // how far this machine's clock is ahead of it
	lines  map[time.Time]string
	raw    string // returned as is, in place of lines
	err    error
	reads  int
	slept  []time.Duration
	said   []string
	during func(*lag) // runs inside each sleep
}

func newLag() *lag {
	return &lag{server: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), lines: map[time.Time]string{}}
}

func (l *lag) ago(d time.Duration, message string) { l.lines[l.server.Add(-d)] = message }

// log answers as the server side does: only what falls inside the window by
// the server's own clock.
func (l *lag) log(_ context.Context, since time.Duration) (string, error) {
	l.reads++
	if l.err != nil {
		return "", l.err
	}
	if l.raw != "" {
		return l.raw, nil
	}
	var out strings.Builder
	for at, message := range l.lines {
		if l.server.Sub(at) < since {
			out.WriteString(at.Format(time.RFC3339Nano) + " " + message + "\n")
		}
	}
	return out.String(), nil
}

func (l *lag) settler() repair.Settler {
	return repair.Settler{
		Window: repair.DefaultSettle,
		Log:    l.log,
		Now:    func() time.Time { return l.server.Add(l.skew) },
		Sleep: func(_ context.Context, d time.Duration) {
			l.slept = append(l.slept, d)
			l.server = l.server.Add(d)
			if l.during != nil {
				l.during(l)
			}
		},
		Say: func(s string) { l.said = append(l.said, s) },
	}
}

func (l *lag) total() (sum time.Duration) {
	for _, d := range l.slept {
		sum += d
	}
	return sum
}

func TestSettleWaitsOutTheRestOfTheWindowAfterArenaUse(t *testing.T) {
	for name, tc := range map[string]struct {
		ago     time.Duration
		message string
		want    time.Duration
	}{
		"a run that ended":  {30 * time.Second, "[2026-01-01 11:59:30:000 INFO] Removed ticking area(s)", 60 * time.Second},
		"a run that began":  {10 * time.Second, "Added ticking area from -16, 0, -16 to 31, 0, 31.", 80 * time.Second},
		"long quiet":        {2 * time.Minute, "Removed ticking area(s)", 0},
		"yard refills only": {time.Second, "[2026-01-01 11:59:59:000 INFO] 40 blocks filled", 0},
	} {
		l := newLag()
		l.ago(tc.ago, tc.message)
		if err := l.settler().Wait(context.Background(), time.Time{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l.total() != tc.want {
			t.Errorf("%s: waited %s, want %s", name, l.total(), tc.want)
		}
		if tc.want == 0 && len(l.said) != 0 {
			t.Errorf("%s: said %q with nothing to wait for", name, l.said)
		}
		if tc.want > 0 && (len(l.said) != 1 || !strings.Contains(l.said[0], tc.want.String()) || !strings.Contains(l.said[0], tc.ago.String()+" ago")) {
			t.Errorf("%s: said %q", name, l.said)
		}
	}
}

func TestSettleStartsOverWhenTheArenaIsUsedDuringTheWait(t *testing.T) {
	l := newLag()
	l.ago(30*time.Second, "Removed ticking area(s)")
	again := false
	l.during = func(l *lag) {
		if !again {
			again = true
			l.ago(20*time.Second, "Removed ticking area(s)")
		}
	}
	if err := l.settler().Wait(context.Background(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if l.total() != 130*time.Second || len(l.said) != 2 {
		t.Errorf("waited %v, said %q", l.slept, l.said)
	}
}

func TestSettleWaitsAfterThisRunsOwnChange(t *testing.T) {
	for _, ago := range []time.Duration{0, 40 * time.Second} {
		l := newLag()
		if err := l.settler().Wait(context.Background(), l.server.Add(-ago)); err != nil {
			t.Fatal(err)
		}
		if want := repair.DefaultSettle - ago; l.total() != want {
			t.Errorf("changed %s ago: waited %s, want %s", ago, l.total(), want)
		}
		if len(l.said) != 1 || !strings.Contains(l.said[0], "this run changed blocks") {
			t.Errorf("changed %s ago: said %q", ago, l.said)
		}
	}
}

// The window is applied by the server, so a wrong clock here must not cut the
// wait short, nor stretch it without bound.
func TestSettleDoesNotTrustThisMachinesClockToEndTheWait(t *testing.T) {
	for _, skew := range []time.Duration{10 * time.Minute, -10 * time.Minute} {
		l := newLag()
		l.skew = skew
		l.ago(30*time.Second, "Removed ticking area(s)")
		if err := l.settler().Wait(context.Background(), time.Time{}); err != nil {
			t.Fatal(err)
		}
		if l.total() < 60*time.Second || l.total() > repair.DefaultSettle || len(l.said) != 1 {
			t.Errorf("clock off by %s: waited %v, said %q", skew, l.slept, l.said)
		}
	}
}

func TestSettleWaitsInFullWhenTheLogCannotBeRead(t *testing.T) {
	for name, set := range map[string]func(*lag){
		"the command fails":   func(l *lag) { l.err = errors.New("pods is forbidden") },
		"lines carry no time": func(l *lag) { l.raw = "unable to retrieve container logs for containerd://abc\n" },
	} {
		l := newLag()
		set(l)
		if err := l.settler().Wait(context.Background(), time.Time{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l.total() != repair.DefaultSettle || l.reads != 1 {
			t.Errorf("%s: waited %v after %d reads", name, l.slept, l.reads)
		}
		if len(l.said) != 1 || !strings.Contains(l.said[0], "cannot read the server log") || !strings.Contains(l.said[0], "1m30s") {
			t.Errorf("%s: said %q", name, l.said)
		}
	}
}

func TestSettleStopsWhenCancelled(t *testing.T) {
	l := newLag()
	l.ago(time.Second, "Removed ticking area(s)")
	ctx, cancel := context.WithCancel(context.Background())
	l.during = func(*lag) { cancel() }
	err := l.settler().Wait(ctx, time.Time{})
	if !errors.Is(err, context.Canceled) || len(l.slept) != 1 || l.reads != 1 {
		t.Errorf("err %v, slept %v, read %d times", err, l.slept, l.reads)
	}
}

func TestSettleOffReadsNothing(t *testing.T) {
	l := newLag()
	l.ago(time.Second, "Removed ticking area(s)")
	s := l.settler()
	s.Window = 0
	if err := s.Wait(context.Background(), l.server); err != nil {
		t.Fatal(err)
	}
	if l.reads != 0 || len(l.slept) != 0 || len(l.said) != 0 {
		t.Errorf("read %d, slept %v, said %q", l.reads, l.slept, l.said)
	}
}
