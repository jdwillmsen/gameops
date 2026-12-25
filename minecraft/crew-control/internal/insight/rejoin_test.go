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

// A unit completes four a minute until the 25th, is away, and comes back.
func TestThroughputAfterAUnitComesBack(t *testing.T) {
	for name, c := range map[string]struct {
		// away is the span the unit is offline for, stopped whether that was
		// declared, and resume when it completes again, if it does.
		away    [2]time.Duration
		stopped bool
		resume  time.Duration
		// by is when the warning must be raised, zero for never.
		by time.Duration
	}{
		"rejoins and never works":   {away: [2]time.Duration{25 * time.Minute, 27 * time.Minute}, by: 34 * time.Minute},
		"restarted and never works": {away: [2]time.Duration{25 * time.Minute, 29 * time.Minute}, stopped: true, by: 36 * time.Minute},
		"rejoins slow to start":     {away: [2]time.Duration{25 * time.Minute, 26 * time.Minute}, resume: 28 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			var evs []events.Event
			for at := time.Duration(0); at < 45*time.Minute; at += 15 * time.Second {
				if at < c.away[0] || (c.resume > 0 && at >= c.resume) {
					evs = append(evs, stored("u", t0.Add(at), "task_done", ""))
				}
			}
			m := events.NewMemory()
			if err := m.Append(context.Background(), evs); err != nil {
				t.Fatal(err)
			}
			tr := NewTracker()
			r := NewRunner(m, tr)
			now := t0
			r.Now = func() time.Time { return now }
			away := func() bool { d := now.Sub(t0); return d >= c.away[0] && d < c.away[1] }
			r.Online = func() map[string]bool { return map[string]bool{"u": !away()} }
			r.Stopped = func() map[string]bool { return map[string]bool{"u": c.stopped && away()} }
			var raised time.Duration
			for ; !now.After(t0.Add(45 * time.Minute)); now = now.Add(Tick) {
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
