package insight

import (
	"context"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// A unit that was stopped or offline did nothing because it could not, which
// is not a drop in its work.
func TestNoThroughputDropForAUnitThatWasAway(t *testing.T) {
	const worked = 25
	m := events.NewMemory()
	var evs []events.Event
	for k := range worked * 4 {
		evs = append(evs, stored("u", t0.Add(time.Duration(k)*15*time.Second), "task_done", ""))
	}
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name            string
		awayFrom, until int
		want            int
	}{
		{"connected and no longer completing", 0, 0, 1},
		{"away now", worked, 60, 0},
		{"back a moment ago", worked, 29, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr := NewTracker()
			r := NewRunner(m, tr)
			now := t0
			r.Now = func() time.Time { return now }
			r.Online = func() map[string]bool {
				at := int(now.Sub(t0) / time.Minute)
				return map[string]bool{"u": at < c.awayFrom || at >= c.until}
			}
			for ; !now.After(t0.Add(30 * time.Minute)); now = now.Add(Tick) {
				r.Once(context.Background())
			}
			if got := countRules(tr.List(), StateFiring)[RuleThroughput]; got != c.want {
				t.Fatalf("R2 firing = %d, want %d", got, c.want)
			}
		})
	}
}
