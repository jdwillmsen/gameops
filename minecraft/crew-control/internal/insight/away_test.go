package insight

import (
	"context"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// A minute a unit was not there to work is no sample of how fast it works,
// and being away now and then must not hide that it has slowed.
func TestThroughputLeavesOutTheMinutesAUnitWasAway(t *testing.T) {
	never := func(time.Duration) bool { return false }
	between := func(from, to int) func(time.Duration) bool {
		return func(at time.Duration) bool {
			return at >= time.Duration(from)*time.Minute && at < time.Duration(to)*time.Minute
		}
	}
	// One minute in every five, from once it has a baseline.
	blips := func(at time.Duration) bool { return at >= 20*time.Minute && at%(5*time.Minute) < time.Minute }

	for _, c := range []struct {
		name string
		// A unit completes four a minute until slowAt, then perTenMinutes.
		slowAt, perTenMinutes int
		offline, stopped      func(time.Duration) bool
		// warn is whether R2 ever fires, and firing whether it still does at
		// the end, having fired only once.
		warn, firing bool
	}{
		{"connected and completing nothing", 25, 0, never, never, true, true},
		{"goes offline and stays", 25, 0, between(25, 60), never, false, false},
		{"is stopped and stays", 25, 0, between(25, 60), between(25, 60), false, false},
		{"started again and not yet working", 25, 0, between(25, 29), between(25, 29), false, false},
		{"a steady unit that blips", 60, 0, blips, never, false, false},
		{"drops to nothing between blips", 25, 0, blips, never, true, true},
		{"drops to a tenth between blips", 25, 4, blips, never, true, true},
		{"a blip while the warning fires", 20, 0, between(27, 28), never, true, true},
		{"too few minutes left to judge", 25, 0, between(8, 20), never, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := events.NewMemory()
			var evs []events.Event
			for k := range c.slowAt * 4 {
				at := time.Duration(k) * 15 * time.Second
				if !c.offline(at) {
					evs = append(evs, stored("u", t0.Add(at), "task_done", ""))
				}
			}
			for k := range (30 - min(c.slowAt, 30)) * c.perTenMinutes / 10 {
				at := time.Duration(c.slowAt)*time.Minute + time.Duration(k)*10*time.Minute/time.Duration(c.perTenMinutes)
				evs = append(evs, stored("u", t0.Add(at+90*time.Second), "task_done", ""))
			}
			if err := m.Append(context.Background(), evs); err != nil {
				t.Fatal(err)
			}
			tr := NewTracker()
			r := NewRunner(m, tr)
			now := t0
			r.Now = func() time.Time { return now }
			r.Online = func() map[string]bool { return map[string]bool{"u": !c.offline(now.Sub(t0))} }
			r.Stopped = func() map[string]bool { return map[string]bool{"u": c.stopped(now.Sub(t0))} }
			raised, was := 0, false
			for ; !now.After(t0.Add(32 * time.Minute)); now = now.Add(Tick) {
				r.Once(context.Background())
				is := countRules(tr.List(), StateFiring)[RuleThroughput] == 1
				if is && !was {
					raised++
				}
				was = is
			}
			if (raised > 0) != c.warn || was != c.firing || raised > 1 {
				t.Fatalf("raised %d times, firing at the end %v; want warn %v, firing %v", raised, was, c.warn, c.firing)
			}
		})
	}
}
