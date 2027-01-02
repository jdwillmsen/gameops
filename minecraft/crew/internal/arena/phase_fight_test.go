package arena

import (
	"strings"
	"testing"
	"time"
)

// A phase's time is time spent fighting: the entrance before it does not count.
func TestBossPhasesCountFromWhenTheBarriersGo(t *testing.T) {
	for _, lift := range []bool{true, false} {
		w, s := newWorld(), newSim()
		var gone, fired time.Time
		f := &FakeConsole{Respond: func(cmd string) (string, error) {
			c := unguarded(cmd)
			if strings.Contains(cmd, "structure load "+showPrefix+"lift") && gone.IsZero() {
				gone = w.clock
			}
			if c == "effect @e[tag=arena_boss] speed 600 1" {
				fired = w.clock
			}
			for _, p := range []string{"structure ", "scoreboard objectives add gameops", "scoreboard players test show_", "scoreboard objectives remove gameops", "execute if score show_", "execute unless score show_", "execute if block", "execute unless block", "time ", "save ", "tickingarea add 3", "testfor @e[x=", "fill "} {
				if strings.HasPrefix(cmd, p) || strings.Contains(cmd, "structure ") {
					return w.Exec(cmd)
				}
			}
			return s.Exec(cmd)
		}}
		s.bossRefill, s.countStep = 40, 0
		boss := Wave{Name: "Boss", Boss: true, Mobs: []Mob{{Mob: "ravager", Count: 1, Tier: 5, Pen: 0}},
			Phases: []Phase{{At: Duration{10 * time.Second}, Commands: []string{"effect @e[tag=arena_boss] speed 600 1"}}}}
		d := newDirector(f, testBook(boss), &fakeClock{})
		d.Layout, d.OpenStartGate, d.Lift = arenaLayout(), false, lift
		d.Now = func() time.Time { return w.clock }
		d.Sleep = func(dur time.Duration) { w.clock = w.clock.Add(dur) }
		start := w.clock
		if _, err := d.Run(); err != nil {
			t.Fatal(err)
		}
		from := start
		if lift {
			from = gone
		}
		if after := fired.Sub(from); fired.IsZero() || after < 10*time.Second || after > 13*time.Second {
			t.Errorf("lift %v: the phase fired %v after the fight began", lift, after)
		}
	}
}
