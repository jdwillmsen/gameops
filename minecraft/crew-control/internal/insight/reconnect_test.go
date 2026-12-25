package insight

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

func TestKeepsReconnecting(t *testing.T) {
	const length = 90 * time.Minute
	every := func(period time.Duration, units ...string) map[string][]time.Duration {
		m := map[string][]time.Duration{}
		for _, u := range units {
			for at := 5 * time.Minute; at <= 45*time.Minute; at += period {
				m[u] = append(m[u], at)
			}
		}
		return m
	}
	at := func(mins ...int) []time.Duration {
		var out []time.Duration
		for _, m := range mins {
			out = append(out, time.Duration(m)*time.Minute)
		}
		return out
	}
	for name, tc := range map[string]struct {
		drops map[string][]time.Duration
		// lost and failed are session errors after and before the spawn.
		lost, failed map[string][]time.Duration
		// stopped is the span u1 is declared stopped, if any.
		stopped [2]time.Duration
		want    int
	}{
		"every 150s":                {drops: every(150*time.Second, "u1"), want: 1},
		"every 180s":                {drops: every(180*time.Second, "u1"), want: 1},
		"every 210s":                {drops: every(210*time.Second, "u1"), want: 1},
		"every 240s":                {drops: every(240*time.Second, "u1"), want: 1},
		"three drops":               {drops: map[string][]time.Duration{"u1": at(5, 8, 11)}},
		"four spread out":           {drops: map[string][]time.Duration{"u1": at(5, 11, 17, 23)}},
		"a late drop keeps it":      {drops: map[string][]time.Duration{"u1": at(5, 10, 15, 20, 29)}, want: 1},
		"the whole world at once":   {drops: every(3*time.Minute, "u1", "u2", "u3", "u4")},
		"sessions lost every 150s":  {lost: every(150*time.Second, "u1"), want: 1},
		"sessions lost every 210s":  {lost: every(210*time.Second, "u1"), want: 1},
		"all sessions lost at once": {lost: every(3*time.Minute, "u1", "u2", "u3", "u4")},
		"failed joins":              {failed: every(3*time.Minute, "u1")},
		"two outages seen twice":    {drops: map[string][]time.Duration{"u1": at(5, 10)}, lost: map[string][]time.Duration{"u1": {5*time.Minute + 40*time.Second, 10*time.Minute + 40*time.Second}}},
		"both kinds apart":          {drops: map[string][]time.Duration{"u1": at(5, 11)}, lost: map[string][]time.Duration{"u1": at(8, 14)}, want: 1},
		"half the world":            {drops: every(3*time.Minute, "u1", "u2")},
		"one of four":               {drops: every(3*time.Minute, "u2"), want: 1},
		"planned stops":             {drops: map[string][]time.Duration{"u1": at(5, 8, 11, 14)}, stopped: [2]time.Duration{14 * time.Minute, 20 * time.Minute}},
		"stop between drops":        {drops: map[string][]time.Duration{"u1": at(5, 7, 14, 17)}, stopped: [2]time.Duration{9 * time.Minute, 12 * time.Minute}},
		"looping after its restart": {drops: map[string][]time.Duration{"u1": at(20, 22, 24, 26)}, stopped: [2]time.Duration{9 * time.Minute, 12 * time.Minute}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			mem, tracker := events.NewMemory(), NewTracker()
			r := NewRunner(mem, tracker)
			now := t0
			r.Now = func() time.Time { return now }
			all := []string{"u1", "u2", "u3", "u4"}
			r.Worlds = func() map[string]string { return map[string]string{"u1": "w", "u2": "w", "u3": "w", "u4": "w"} }
			down := func() bool { d := now.Sub(t0); return d >= tc.stopped[0] && d < tc.stopped[1] }
			r.Online = func() map[string]bool {
				m := map[string]bool{}
				for _, u := range all {
					m[u] = !(u == "u1" && down())
				}
				return m
			}
			r.Stopped = func() map[string]bool { return map[string]bool{"u1": down()} }
			for ; now.Sub(t0) <= length; now = now.Add(Tick) {
				for _, k := range []struct {
					kind, text string
					at         map[string][]time.Duration
				}{{"offline", "", tc.drops}, {"session_error", "read: connection lost", tc.lost}, {"session_error", "dial: refused", tc.failed}} {
					for u, ds := range k.at {
						if slices.Contains(ds, now.Sub(t0)) {
							e := stored(u, now, k.kind, "")
							if k.text != "" {
								e.Payload = json.RawMessage(`{"reason_text":"` + k.text + `"}`)
							}
							mem.Append(context.Background(), []events.Event{e})
						}
					}
				}
				r.Once(context.Background())
			}
			got := 0
			for _, in := range tracker.List() {
				if in.Rule != RuleReconnects {
					continue
				}
				got++
				if in.State != StateResolved {
					t.Errorf("%s still firing after it stayed connected", in.Unit)
				}
			}
			if got != tc.want {
				t.Errorf("warnings = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestReconnectingDoesNotHideNoProgress(t *testing.T) {
	stalled := []Finding{{Rule: RuleNoProgress, Unit: "u1"}}
	if got := uncovered(stalled, []Finding{{Rule: RuleReconnects, Unit: "u1"}}); len(got) != 1 {
		t.Errorf("no-progress findings = %d, want 1", len(got))
	}
}

func TestOneDropStandsForOneOfTheOtherKind(t *testing.T) {
	at := func(s int, session bool) drop { return drop{at: time.Unix(int64(s), 0), session: session} }
	for name, tc := range map[string]struct {
		drops []drop
		want  int
	}{
		"one outage seen twice":   {[]drop{at(0, false), at(36, true)}, 1},
		"session seen first":      {[]drop{at(0, true), at(20, false)}, 1},
		"a second lost session":   {[]drop{at(0, false), at(20, true), at(50, true)}, 2},
		"a second status drop":    {[]drop{at(0, true), at(20, false), at(50, false)}, 2},
		"two outages close by":    {[]drop{at(0, false), at(20, false), at(36, true), at(56, true)}, 2},
		"too far apart to be one": {[]drop{at(0, false), at(61, true)}, 2},
	} {
		if got := len(outages(tc.drops, time.Minute)); got != tc.want {
			t.Errorf("%s: %d drops, want %d", name, got, tc.want)
		}
	}
}
