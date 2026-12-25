package insight

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

func health(h float32) *float32 { return &h }

// well is a healthy unit in daylight, answering polls.
func well(at time.Time) UnitNow {
	return UnitNow{Online: true, Health: health(20), DayPhase: "day", Seen: at}
}

func waitingUnit(at time.Time) UnitNow {
	u := well(at)
	u.Waiting = "w1"
	return u
}

func hungUnit(at time.Time) UnitNow {
	u := well(at)
	u.Task, u.Template, u.ProgressAt = "t1", "craft", t0
	return u
}

// watch runs R7 every Tick for d and returns the units it names at the end.
func watch(s Stalls, from time.Time, d time.Duration, unit func(time.Time) UnitNow) (Stalls, []Finding) {
	var fs []Finding
	for at := from; !at.After(from.Add(d)); at = at.Add(Tick) {
		s, fs = NoProgress(DefaultConfig(), at, s, map[string]UnitNow{"u": unit(at)})
	}
	return s, fs
}

func TestNoProgress(t *testing.T) {
	with := func(base func(time.Time) UnitNow, edit func(*UnitNow, time.Time)) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := base(at)
			edit(&u, at)
			return u
		}
	}
	for _, c := range []struct {
		name string
		unit func(time.Time) UnitNow
		want bool
	}{
		{"idle with work waiting", waitingUnit, true},
		{"hung task of a rare kind", hungUnit, true},
		{"nothing queued or running", well, false},
		{"parked: held from work", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.Held = true }), false},
		{"offline", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.Online = false }), false},
		{"dead or respawning", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Dead = true }), false},
		{"working without its kit", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.Degraded = true }), false},
		{"under attack", with(hungUnit, func(u *UnitNow, _ time.Time) { u.UnderAttack = true }), false},
		{"resting to heal", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.Health = health(8) }), false},
		{"health not reported", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.Health = nil }), false},
		{"dusk", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.DayPhase = "dusk" }), false},
		{"night", with(hungUnit, func(u *UnitNow, _ time.Time) { u.DayPhase = "night" }), false},
		{"day phase not reported", with(waitingUnit, func(u *UnitNow, _ time.Time) { u.DayPhase = "" }), false},
		{"polls stopped answering", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Seen = t0 }), false},
		{"progress time unknown", with(hungUnit, func(u *UnitNow, _ time.Time) { u.ProgressAt = time.Time{} }), false},
		{"follow stands still by design", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Template = "follow" }), false},
		{"shelter waits for dawn", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Template = "shelter" }), false},
		{"use_bed waits for morning", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Template = "use_bed" }), false},
		{"template this build does not know", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Template = "Steve's secret job" }), false},
		// A build, a shaft or a walk advances its counter or moves.
		{"long task that keeps advancing", with(hungUnit, func(u *UnitNow, at time.Time) {
			u.Template, u.ProgressAt = "build_blueprint", at.Add(-at.Sub(t0)%(4*time.Minute))
		}), false},
		{"short tasks queued back to back", with(waitingUnit, func(u *UnitNow, at time.Time) {
			u.Waiting = strconv.Itoa(int(at.Sub(t0) / time.Minute))
		}), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, fs := watch(nil, t0, 30*time.Minute, c.unit)
			if got := len(fs) == 1; got != c.want {
				t.Fatalf("findings = %+v, want firing %v", fs, c.want)
			}
			if c.want && (fs[0].Rule != RuleNoProgress || fs[0].Unit != "u" || fs[0].Severity != SevWarn) {
				t.Fatalf("finding = %+v", fs[0])
			}
		})
	}
}

func TestNoProgressWaitsForTheThreshold(t *testing.T) {
	s, fs := watch(nil, t0, 5*time.Minute-Tick, waitingUnit)
	if len(fs) != 0 {
		t.Fatalf("early: %+v", fs)
	}
	if _, fs = watch(s, t0.Add(5*time.Minute), 0, waitingUnit); len(fs) != 1 {
		t.Fatalf("at the threshold: %+v", fs)
	}
}

func TestNoProgressResolvesAndDoesNotFlap(t *testing.T) {
	s, fs := watch(nil, t0, 6*time.Minute, hungUnit)
	if len(fs) != 1 {
		t.Fatalf("setup: %+v", fs)
	}
	moved := func(at time.Time) UnitNow {
		u := hungUnit(at)
		u.ProgressAt = t0.Add(6*time.Minute + Tick)
		return u
	}
	at := t0.Add(6*time.Minute + Tick)
	if s, fs = watch(s, at, 0, moved); len(fs) != 0 {
		t.Fatalf("progress must resolve at once: %+v", fs)
	}
	if _, fs = watch(s, at.Add(Tick), 4*time.Minute, moved); len(fs) != 0 {
		t.Fatalf("a second stall needs its own threshold: %+v", fs)
	}
}

// Night, a fight or one late poll do not mean a warned-about unit recovered.
func TestNoProgressHoldsThroughPasses(t *testing.T) {
	for name, edit := range map[string]func(*UnitNow){
		"night":     func(u *UnitNow) { u.DayPhase = "night" },
		"attack":    func(u *UnitNow) { u.UnderAttack = true },
		"health":    func(u *UnitNow) { u.Health = health(5) },
		"late poll": func(u *UnitNow) { u.Seen = t0 },
	} {
		s, _ := watch(nil, t0, 6*time.Minute, hungUnit)
		_, fs := watch(s, t0.Add(6*time.Minute+Tick), 3*time.Minute, func(at time.Time) UnitNow {
			u := hungUnit(at)
			edit(&u)
			return u
		})
		if len(fs) != 1 {
			t.Errorf("%s: %+v", name, fs)
		}
	}
}

func TestNoProgressForgetsAcrossAGapAndARestart(t *testing.T) {
	s, _ := watch(nil, t0, 4*time.Minute, hungUnit)
	if _, fs := watch(s, t0.Add(20*time.Minute), 0, hungUnit); len(fs) != 0 {
		t.Fatalf("after unwatched minutes: %+v", fs)
	}
	if _, fs := watch(nil, t0.Add(time.Hour), 4*time.Minute, hungUnit); len(fs) != 0 {
		t.Fatalf("just restarted: %+v", fs)
	}
}

func appendAll(t *testing.T, m *events.Memory, evs ...events.Event) {
	t.Helper()
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
}

// R1 and R2 already name a unit; R7 must not add a second warning for it.
func TestNoProgressStaysOutOfOtherRulesWay(t *testing.T) {
	m := events.NewMemory()
	for k := 0; k < 4; k++ {
		appendAll(t, m, stored("u", t0.Add(time.Duration(k)*time.Second), "task_failed", "no_path"))
	}
	r := NewRunner(m, NewTracker())
	r.Activity = func(context.Context) map[string]UnitNow { return map[string]UnitNow{"u": waitingUnit(r.Now())} }
	for at := t0.Add(time.Minute); at.Before(t0.Add(20 * time.Minute)); at = at.Add(Tick) {
		r.Now = func() time.Time { return at }
		r.Once(context.Background())
	}
	got := countRules(r.Tracker.List(), StateFiring)
	if len(got) != 1 || got[RuleZeroSuccess] != 1 {
		t.Fatalf("firing = %v, want R1 alone", got)
	}
}
