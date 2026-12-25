package insight

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// A unit completes four a minute until the 25th, and is then away, out of the
// world, or on a new connection.
func TestThroughputAfterAUnitComesBack(t *testing.T) {
	const m = time.Minute
	for name, c := range map[string]struct {
		// away is the span the unit is offline for, stopped whether that was
		// declared, out the span it is not in the world, reconnect when its
		// connection is replaced, and resume when it completes again, if it
		// does.
		away      [2]time.Duration
		stopped   bool
		out       [2]time.Duration
		reconnect time.Duration
		resume    time.Duration
		// by is when the warning must be raised, zero for never.
		by time.Duration
	}{
		"rejoins and never works":   {away: [2]time.Duration{25 * m, 27 * m}, by: 34 * m},
		"restarted and never works": {away: [2]time.Duration{25 * m, 29 * m}, stopped: true, by: 36 * m},
		"rejoins slow to start":     {away: [2]time.Duration{25 * m, 26 * m}, resume: 28 * m},
		"joins long after its status API answers": {
			away: [2]time.Duration{25 * m, 26 * m}, out: [2]time.Duration{26 * m, 28*m + 30*time.Second}, resume: 32 * m,
		},
		"joins long after its status API answers and never works": {
			away: [2]time.Duration{25 * m, 26 * m}, out: [2]time.Duration{26 * m, 28*m + 30*time.Second}, by: 35 * m,
		},
		"server restarts under it":                 {out: [2]time.Duration{25 * m, 27 * m}, resume: 29*m + 30*time.Second},
		"server restarts and it never works again": {out: [2]time.Duration{25 * m, 27 * m}, by: 34 * m},
		"never gets into the world":                {out: [2]time.Duration{25 * m, 60 * m}, by: 37 * m},
		"reconnects between two ticks":             {reconnect: 25*m + 5*time.Second, resume: 28*m + 30*time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			var evs []events.Event
			for at := time.Duration(0); at < 45*m; at += 15 * time.Second {
				if at < 25*m || (c.resume > 0 && at >= c.resume) {
					evs = append(evs, stored("u", t0.Add(at), "task_done", ""))
				}
			}
			mem := events.NewMemory()
			if err := mem.Append(context.Background(), evs); err != nil {
				t.Fatal(err)
			}
			tr := NewTracker()
			r := NewRunner(mem, tr)
			now := t0
			r.Now = func() time.Time { return now }
			within := func(span [2]time.Duration) bool { d := now.Sub(t0); return d >= span[0] && d < span[1] }
			r.Online = func() map[string]bool { return map[string]bool{"u": !within(c.away)} }
			r.Stopped = func() map[string]bool { return map[string]bool{"u": c.stopped && within(c.away)} }
			r.InWorld = func() map[string]string {
				switch {
				case within(c.away) || within(c.out):
					return map[string]string{}
				case c.reconnect > 0 && now.Sub(t0) >= c.reconnect:
					return map[string]string{"u": "second"}
				}
				return map[string]string{"u": "first"}
			}
			var raised time.Duration
			for ; !now.After(t0.Add(45 * m)); now = now.Add(Tick) {
				r.Once(context.Background())
				if raised == 0 && countRules(tr.List(), StateFiring)[RuleThroughput] == 1 {
					raised = now.Sub(t0)
				}
			}
			if (raised > 0) != (c.by > 0) || raised > c.by {
				t.Fatalf("raised at %v, want by %v (0 for never)", raised, c.by)
			}
		})
	}
}

// The first tick can run before the first poll, when nothing is seen yet.
// That must not count as a return, or a server restart soon after gets no
// grace.
func TestThroughputGraceSurvivesAFirstTickWithNothingPolled(t *testing.T) {
	const m = time.Minute
	for name, c := range map[string]struct {
		resume, by time.Duration
	}{
		"works again": {resume: 9*m + 30*time.Second},
		"never works": {by: 15 * m},
	} {
		t.Run(name, func(t *testing.T) {
			var evs []events.Event
			for at := -30 * m; at < 25*m; at += 15 * time.Second {
				if at < 5*m || (c.resume > 0 && at >= c.resume) {
					evs = append(evs, stored("u", t0.Add(at), "task_done", ""))
				}
			}
			mem := events.NewMemory()
			if err := mem.Append(context.Background(), evs); err != nil {
				t.Fatal(err)
			}
			tr := NewTracker()
			r := NewRunner(mem, tr)
			now := t0
			r.Now = func() time.Time { return now }
			r.Online = func() map[string]bool { return map[string]bool{"u": now.After(t0)} }
			r.InWorld = func() map[string]string {
				if d := now.Sub(t0); d == 0 || (d >= 5*m && d < 7*m) {
					return map[string]string{}
				}
				return map[string]string{"u": "first"}
			}
			var raised time.Duration
			for ; !now.After(t0.Add(25 * m)); now = now.Add(Tick) {
				r.Once(context.Background())
				if raised == 0 && countRules(tr.List(), StateFiring)[RuleThroughput] == 1 {
					raised = now.Sub(t0)
				}
			}
			if (raised > 0) != (c.by > 0) || raised > c.by {
				t.Fatalf("raised at %v, want by %v (0 for never)", raised, c.by)
			}
		})
	}
}

// The lab's events around the rollout of 2026-12-25, when every unit and
// crew-control restarted together and R2 named units that were only starting.
func TestThroughputQuietAfterTheRollout(t *testing.T) {
	f, err := os.Open("testdata/rejoin.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var evs []events.Event
	back := map[string]time.Time{}
	for _, row := range rows {
		sec, err := strconv.ParseFloat(row[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		at := time.UnixMilli(int64(sec * 1000)).UTC()
		count, _ := strconv.Atoi(row[4])
		p, _ := json.Marshal(map[string]any{"template": row[3], "count": count})
		evs = append(evs, events.Event{Unit: row[0], At: at, Kind: row[2], Severity: events.SevInfo, Outcome: row[5], Payload: p})
		if row[2] == "online" {
			back[row[0]] = at
		}
	}
	if len(back) != 3 {
		t.Fatalf("units coming back = %d, want 3", len(back))
	}
	m := events.NewMemory()
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	tr := NewTracker()
	r := NewRunner(m, tr)
	// When the new crew-control started listening, its units not yet back.
	now := time.Date(2026, 12, 25, 9, 19, 56, 0, time.UTC)
	r.Now = func() time.Time { return now }
	r.Online = func() map[string]bool {
		out := map[string]bool{}
		for u, at := range back {
			out[u] = !now.Before(at)
		}
		return out
	}
	for end := now.Add(13 * time.Minute); now.Before(end); now = now.Add(Tick) {
		r.Once(context.Background())
		for _, in := range tr.List() {
			if in.Rule == RuleThroughput {
				t.Fatalf("R2 on %s at %s", in.Unit, now.Format(time.TimeOnly))
			}
		}
	}
}
