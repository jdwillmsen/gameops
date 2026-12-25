package insight

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// The lab's rollout of 2026-12-25 16:06, when the units and crew-control
// restarted together: R2 named these 17 units, some before they had spawned,
// and the session errors of their stopping raised R4.
func TestThroughputQuietAfterARolloutThatRestartsTheRunner(t *testing.T) {
	f, err := os.Open("testdata/restart.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var evs []events.Event
	spawned := map[string]time.Time{}
	for _, row := range rows {
		sec, err := strconv.ParseFloat(row[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		at := time.UnixMilli(int64(sec * 1000)).UTC()
		if row[2] == "spawned" {
			spawned[row[0]] = at
			continue
		}
		count, _ := strconv.Atoi(row[4])
		p, _ := json.Marshal(map[string]any{"template": row[3], "count": count})
		evs = append(evs, events.Event{Unit: row[0], At: at, Kind: row[2], Severity: events.SevInfo, Outcome: row[5], Payload: p})
	}
	if len(spawned) != 17 {
		t.Fatalf("units spawning = %d, want 17", len(spawned))
	}
	// When the new crew-control started listening, with nothing polled yet.
	start := time.Date(2026, 12, 25, 16, 6, 33, 0, time.UTC)
	now := start
	m := events.NewMemory()
	tr := NewTracker()
	r := NewRunner(m, tr)
	r.Now = func() time.Time { return now }
	// A unit's Service routes to it only once it has spawned.
	there := func(u string) bool { return now.After(start) && !now.Before(spawned[u]) }
	r.Online = func() map[string]bool {
		out := map[string]bool{}
		for u := range spawned {
			out[u] = there(u)
		}
		return out
	}
	r.InWorld = func() map[string]string {
		out := map[string]string{}
		for u := range spawned {
			if there(u) {
				out[u] = "session"
			}
		}
		return out
	}
	slices.SortFunc(evs, func(a, b events.Event) int { return a.At.Compare(b.At) })
	stored := 0
	var named []string
	for end := start.Add(11 * time.Minute); now.Before(end); now = now.Add(Tick) {
		// The store holds only what has happened by now.
		n := stored
		for n < len(evs) && !evs[n].At.After(now) {
			n++
		}
		if err := m.Append(context.Background(), evs[stored:n]); err != nil {
			t.Fatal(err)
		}
		stored = n
		r.Once(context.Background())
		for _, in := range tr.List() {
			if in.Rule == RuleCommonMode {
				t.Fatalf("R4 at %s", now.Format(time.TimeOnly))
			}
			if in.Rule == RuleThroughput && !slices.Contains(named, in.Unit) {
				named = append(named, in.Unit)
				t.Logf("R2 on %s at %s", in.Unit, now.Format(time.TimeOnly))
			}
		}
	}
	if len(named) > 0 {
		t.Fatalf("R2 named %d units, want none", len(named))
	}
}

// A unit completes four a minute. crew-control restarts at the 0th minute,
// having heard of nothing from shortly before, as happens when what it was
// not running for is lost or the units restart with it.
func TestThroughputAfterTheRunnerRestarts(t *testing.T) {
	const m, never = time.Minute, time.Hour
	for name, c := range map[string]struct {
		// stops is when the unit stops completing, resume when it starts
		// again (never, past the run), and spawns when a unit restarted along with crew-control is
		// back in the world.
		stops, resume, spawns time.Duration
		// by is when the warning must be raised, zero for never.
		by time.Duration
	}{
		"restarted alone":                    {stops: -2 * m, resume: 0},
		"restarted with the unit":            {stops: -2 * m, resume: 2 * m, spawns: m},
		"unit stopped as it restarted":       {stops: 0, resume: never, by: 7 * m},
		"unit stopped just before":           {stops: -3 * m, resume: never, by: 7 * m},
		"unit stopped eight minutes before":  {stops: -8 * m, resume: never, by: 7 * m},
		"restarted together, it never works": {stops: -2 * m, resume: never, spawns: m, by: 8 * m},
	} {
		t.Run(name, func(t *testing.T) {
			var evs []events.Event
			for at := -40 * m; at < 20*m; at += 15 * time.Second {
				if at < c.stops || at >= c.resume {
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
			there := func() bool { return now.After(t0) && now.Sub(t0) >= c.spawns }
			r.Online = func() map[string]bool { return map[string]bool{"u": there()} }
			r.InWorld = func() map[string]string {
				if there() {
					return map[string]string{"u": "session"}
				}
				return map[string]string{}
			}
			var raised time.Duration
			for ; !now.After(t0.Add(12 * m)); now = now.Add(Tick) {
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

// Six units complete four a minute, stop together at once and each lose their
// session five seconds later. crew-control starts at the 0th minute.
func TestCommonModeAroundARunnerRestart(t *testing.T) {
	const m = time.Minute
	for name, c := range map[string]struct {
		stops time.Duration
		// by is when R4 must be raised, zero for never.
		by time.Duration
	}{
		"they stopped before it started": {stops: -2 * m},
		"they stop while it watches":     {stops: 10 * m, by: 12 * m},
	} {
		t.Run(name, func(t *testing.T) {
			var evs []events.Event
			units := []string{"a", "b", "c", "d", "e", "f"}
			for _, u := range units {
				for at := -30 * m; at < c.stops; at += 15 * time.Second {
					evs = append(evs, stored(u, t0.Add(at), "task_done", ""))
				}
				evs = append(evs, stored(u, t0.Add(c.stops+5*time.Second), "session_error", "session_lost"))
			}
			slices.SortStableFunc(evs, func(a, b events.Event) int { return a.At.Compare(b.At) })
			now := t0
			mem := events.NewMemory()
			tr := NewTracker()
			r := NewRunner(mem, tr)
			r.Now = func() time.Time { return now }
			n := 0
			var raised time.Duration
			for ; !now.After(t0.Add(15 * m)); now = now.Add(Tick) {
				from := n
				for n < len(evs) && !evs[n].At.After(now) {
					n++
				}
				if err := mem.Append(context.Background(), evs[from:n]); err != nil {
					t.Fatal(err)
				}
				r.Once(context.Background())
				if raised == 0 && countRules(tr.List(), StateFiring)[RuleCommonMode] == 1 {
					// Zero means never, and the first tick is at zero.
					raised = max(now.Sub(t0), time.Nanosecond)
				}
			}
			if (raised > 0) != (c.by > 0) || raised > c.by {
				t.Fatalf("R4 raised at %v, want by %v (0 for never)", raised, c.by)
			}
		})
	}
}
