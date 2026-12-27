package insight

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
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
		{"task says what it is waiting for", with(hungUnit, func(u *UnitNow, _ time.Time) { u.Blocked = true }), false},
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
			u.DoneAt = t0.Add(at.Sub(t0).Truncate(time.Minute))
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

// smeltingUnit is a furnace wait as the unit reports it: no counter and no
// movement until the result is collected.
func smeltingUnit(at time.Time) UnitNow {
	u := hungUnit(at)
	u.Template, u.Skill = "smelt", "smelt"
	return u
}

func TestNoProgressSmelting(t *testing.T) {
	old := func(template string) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := hungUnit(at)
			u.Template = template
			return u
		}
	}
	for name, unit := range map[string]func(time.Time) UnitNow{
		"smelt": smeltingUnit, "unit too old to name its skill": old("smelt"),
	} {
		s, fs := watch(nil, t0, 15*time.Minute, unit)
		if len(fs) != 0 {
			t.Errorf("%s within a furnace's time: %+v", name, fs)
		}
		if _, fs = watch(s, t0.Add(15*time.Minute+Tick), 2*time.Minute, unit); len(fs) != 1 {
			t.Errorf("%s past the unit's own timeout: %+v", name, fs)
		}
	}
	// A chain names itself while it smelts, and its few ingots take under two
	// minutes, so it has the ordinary threshold.
	chain := func(at time.Time) UnitNow {
		u := hungUnit(at)
		u.Template, u.Skill = "iron_age", "other"
		return u
	}
	for name, unit := range map[string]func(time.Time) UnitNow{
		"chain": chain, "chain on a unit too old to name its skill": old("iron_age"), "craft": old("craft"),
	} {
		if _, fs := watch(nil, t0, 6*time.Minute, unit); len(fs) != 1 {
			t.Errorf("%s: %+v", name, fs)
		}
	}
}

// Dusk comes round more often than a smelt's limit, so it must not restart it.
func TestNoProgressHungSmeltSurvivesNights(t *testing.T) {
	unit := func(at time.Time) UnitNow {
		u := smeltingUnit(at)
		u.DayPhase = phaseAt(at.Sub(t0))
		return u
	}
	if _, fs := watch(nil, t0, 21*time.Minute, unit); len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
}

// Time at the furnace says nothing about the step that follows it.
func TestNoProgressAfterSmeltingStartsAfresh(t *testing.T) {
	s, _ := watch(nil, t0, 10*time.Minute, smeltingUnit)
	next := func(at time.Time) UnitNow {
		u := smeltingUnit(at)
		u.Skill = "other"
		return u
	}
	if _, fs := watch(s, t0.Add(10*time.Minute+Tick), 4*time.Minute, next); len(fs) != 0 {
		t.Fatalf("findings = %+v", fs)
	}
}

func TestNoProgressPassingRestartsTheClock(t *testing.T) {
	night := func(at time.Time) UnitNow {
		u := hungUnit(at)
		u.DayPhase = "night"
		return u
	}
	s, _ := watch(nil, t0, 4*time.Minute, hungUnit)
	s, _ = watch(s, t0.Add(4*time.Minute+Tick), 2*time.Minute, night)
	s, fs := watch(s, t0.Add(6*time.Minute+2*Tick), 4*time.Minute, hungUnit)
	if len(fs) != 0 {
		t.Fatalf("minutes before the night counted: %+v", fs)
	}
	if _, fs = watch(s, t0.Add(10*time.Minute+3*Tick), time.Minute, hungUnit); len(fs) != 1 {
		t.Fatalf("after a whole threshold of day: %+v", fs)
	}
}

func TestNoProgressHoldsAMovedUnitWhileItCouldNotProgress(t *testing.T) {
	// The unit is walked about by a fight or by going to shelter.
	moving := func(edit func(*UnitNow)) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := hungUnit(at)
			u.ProgressAt = at
			edit(&u)
			return u
		}
	}
	attack := func(u *UnitNow) { u.UnderAttack = true }
	for name, edit := range map[string]func(*UnitNow){
		"attack": attack, "dusk": func(u *UnitNow) { u.DayPhase = "dusk" },
	} {
		s, _ := watch(nil, t0, 6*time.Minute, hungUnit)
		at := t0.Add(6*time.Minute + Tick)
		s, fs := watch(s, at, time.Minute, moving(edit))
		if len(fs) != 1 {
			t.Errorf("%s: moved while passing: %+v", name, fs)
		}
		still := func(now time.Time) UnitNow {
			u := hungUnit(now)
			u.ProgressAt = at.Add(time.Minute)
			return u
		}
		if _, fs = watch(s, at.Add(time.Minute+Tick), time.Minute, still); len(fs) != 1 {
			t.Errorf("%s: still where it was left: %+v", name, fs)
		}
	}
	for name, unit := range map[string]func(time.Time) UnitNow{
		"counter": moving(func(u *UnitNow) { attack(u); u.Progress = 1 }),
		"finished": func(at time.Time) UnitNow {
			u := well(at)
			u.UnderAttack, u.DoneAt = true, at
			return u
		},
		"cancelled": func(at time.Time) UnitNow {
			u := well(at)
			u.UnderAttack, u.Cancelled = true, []string{"t1"}
			return u
		},
		"other kind of work": moving(func(u *UnitNow) { attack(u); u.Task, u.Template = "t2", "mine_shaft" }),
		"parked":             moving(func(u *UnitNow) { attack(u); u.Held = true }),
	} {
		s, _ := watch(nil, t0, 6*time.Minute, hungUnit)
		if _, fs := watch(s, t0.Add(6*time.Minute+Tick), 0, unit); len(fs) != 0 {
			t.Errorf("%s must clear at once: %+v", name, fs)
		}
	}
}

func TestNoProgressHoldsWhenTheQueueCannotBeRead(t *testing.T) {
	unread := func(at time.Time) UnitNow {
		u := well(at)
		u.QueueUnknown = true
		return u
	}
	s, _ := watch(nil, t0, 6*time.Minute, waitingUnit)
	at := t0.Add(6*time.Minute + Tick)
	s, fs := watch(s, at, time.Minute, unread)
	if len(fs) != 1 {
		t.Fatalf("unread queue: %+v", fs)
	}
	if _, fs = watch(s, at.Add(time.Minute+Tick), 0, well); len(fs) != 0 {
		t.Fatalf("empty queue: %+v", fs)
	}
	s, _ = watch(nil, t0, 4*time.Minute, waitingUnit)
	if _, fs = watch(s, t0.Add(4*time.Minute+Tick), 3*time.Minute, unread); len(fs) != 0 {
		t.Fatalf("an unread queue raised a warning: %+v", fs)
	}
}

func TestNoProgressGivesWayToCommonMode(t *testing.T) {
	r := NewRunner(replayHour(t), NewTracker())
	r.Activity = func(context.Context) map[string]UnitNow {
		return map[string]UnitNow{"spare": waitingUnit(r.Now())}
	}
	alone := false
	for at := t0.Add(20 * time.Minute); !at.After(t0.Add(31 * time.Minute)); at = at.Add(Tick) {
		r.Now = func() time.Time { return at }
		r.Once(context.Background())
		got := countRules(r.Tracker.List(), StateFiring)
		alone = alone || got[RuleNoProgress] == 1
		if got[RuleCommonMode] == 1 {
			if !alone || got[RuleNoProgress] != 0 {
				t.Fatalf("firing = %v, warned before = %v", got, alone)
			}
			return
		}
	}
	t.Fatal("R4 never fired")
}

// attempts is a haul that fails and is tried again every three minutes, never
// moving an item: half a minute with nothing, then a new task id that walks to
// the empty source and waits there.
func attempts(at time.Time) UnitNow {
	u := well(at)
	d := at.Sub(t0)
	n, into := int(d/(3*time.Minute)), d%(3*time.Minute)
	if into < 30*time.Second {
		if n%2 == 1 {
			u.Waiting = "w" + strconv.Itoa(n)
		}
		return u
	}
	u.Task, u.Template = "haul"+strconv.Itoa(n), "haul"
	u.ProgressAt = t0.Add(time.Duration(n)*3*time.Minute + min(into, 50*time.Second))
	return u
}

func TestReplayRetriesWarnOnce(t *testing.T) {
	m := events.NewMemory()
	r := NewRunner(m, NewTracker())
	r.Activity = func(context.Context) map[string]UnitNow { return map[string]UnitNow{"u": attempts(r.Now())} }
	ids := map[int64]bool{}
	last := ""
	reasons := []string{"no_path", "chunk_not_loaded"}
	for d := time.Duration(0); d <= 30*time.Minute; d += Tick {
		at := t0.Add(d)
		if task := attempts(at).Task; task != last {
			if last != "" {
				appendAll(t, m, stored("u", at, "task_failed", reasons[len(ids)%2]), stored("u", at, "task_failed", reasons[(len(ids)+1)%2]))
			}
			last = task
		}
		r.Now = func() time.Time { return at }
		r.Once(context.Background())
		for _, in := range r.Tracker.List() {
			if in.Rule == RuleNoProgress {
				ids[in.ID] = true
				if in.State != StateFiring {
					t.Fatalf("resolved at %s with nothing hauled", d)
				}
			}
		}
	}
	if len(ids) != 1 {
		t.Fatalf("warnings = %d, want 1", len(ids))
	}
}

func TestNoProgressAfterARetry(t *testing.T) {
	// 7m30s is half a minute into the third attempt's walk.
	const end = 7*time.Minute + 30*time.Second
	retry := func(edit func(*UnitNow, time.Time)) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := attempts(at)
			edit(&u, at)
			return u
		}
	}
	for name, c := range map[string]struct {
		unit  func(time.Time) UnitNow
		clear bool
	}{
		"the retry walks":         {retry(func(u *UnitNow, at time.Time) { u.ProgressAt = at }), false},
		"the retry moves an item": {retry(func(u *UnitNow, _ time.Time) { u.Progress = 1 }), true},
		"a completion":            {retry(func(u *UnitNow, at time.Time) { u.DoneAt = at }), true},
		"other work":              {retry(func(u *UnitNow, _ time.Time) { u.Template = "mine_shaft" }), true},
		"parked":                  {retry(func(u *UnitNow, _ time.Time) { u.Held = true }), true},
	} {
		s, fs := watch(nil, t0, end, attempts)
		if len(fs) != 1 {
			t.Fatalf("setup: %+v", fs)
		}
		if _, fs = watch(s, t0.Add(end+Tick), Tick, c.unit); (len(fs) == 0) != c.clear {
			t.Errorf("%s: %+v, want clear %v", name, fs, c.clear)
		}
	}
	// With no retry and nothing queued, the warning goes after the wait for one.
	s, _ := watch(nil, t0, end, attempts)
	s, fs := watch(s, t0.Add(end+Tick), time.Minute, well)
	if len(fs) != 1 {
		t.Fatalf("between attempts: %+v", fs)
	}
	if _, fs = watch(s, t0.Add(end+time.Minute+2*Tick), 2*time.Minute, well); len(fs) != 0 {
		t.Fatalf("never retried: %+v", fs)
	}
}

// A new walk has no counter, so moving is how it progresses.
func TestNoProgressRetriedWalkClearsByMoving(t *testing.T) {
	walk := func(task string, movedAt time.Time) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := well(at)
			u.Task, u.Template, u.ProgressAt = task, "goto", movedAt
			return u
		}
	}
	s, fs := watch(nil, t0, 6*time.Minute, walk("a", t0))
	if len(fs) != 1 {
		t.Fatalf("setup: %+v", fs)
	}
	at := t0.Add(6*time.Minute + Tick)
	s, fs = watch(s, at, 0, walk("b", at))
	if len(fs) != 1 {
		t.Fatalf("just retried: %+v", fs)
	}
	if _, fs = watch(s, at.Add(Tick), 0, walk("b", at.Add(Tick))); len(fs) != 0 {
		t.Fatalf("walking again: %+v", fs)
	}
}

// Chains count nothing while they mine, so a retried one is only seen to work
// by moving.
func TestNoProgressRetriedChainClearsByMoving(t *testing.T) {
	for _, template := range []string{"bootstrap", "iron_age", "enchanting_table"} {
		run := func(task string, moving bool) func(time.Time) UnitNow {
			return func(at time.Time) UnitNow {
				u := well(at)
				u.Task, u.Template, u.Skill, u.ProgressAt = task, template, "other", t0
				if moving {
					u.ProgressAt = at
				}
				return u
			}
		}
		s, _ := watch(nil, t0, time.Minute, run("a", false))
		if _, fs := watch(s, t0.Add(time.Minute+Tick), 10*time.Minute, run("b", true)); len(fs) != 0 {
			t.Errorf("%s warned while moving: %+v", template, fs)
		}
		s, fs := watch(nil, t0, 6*time.Minute, run("a", false))
		if len(fs) != 1 {
			t.Fatalf("%s setup: %+v", template, fs)
		}
		if _, fs = watch(s, t0.Add(6*time.Minute+Tick), 2*Tick, run("b", true)); len(fs) != 0 {
			t.Errorf("%s still warned once moving: %+v", template, fs)
		}
	}
}

func TestNoProgressEventsReachTheRule(t *testing.T) {
	for _, kind := range []string{"task_done", "task_cancelled"} {
		m := events.NewMemory()
		r := NewRunner(m, NewTracker())
		gone := false
		r.Activity = func(context.Context) map[string]UnitNow {
			if gone {
				return map[string]UnitNow{"u": well(r.Now())}
			}
			return map[string]UnitNow{"u": hungUnit(r.Now())}
		}
		at := t0
		step := func() {
			now := at
			r.Now = func() time.Time { return now }
			r.Once(context.Background())
			at = at.Add(Tick)
		}
		for at.Before(t0.Add(6 * time.Minute)) {
			step()
		}
		if got := countRules(r.Tracker.List(), StateFiring); got[RuleNoProgress] != 1 {
			t.Fatalf("%s setup: %v", kind, got)
		}
		// Without the event this would be held for a retry.
		gone = true
		ended := stored("u", at, kind, "")
		ended.Payload = []byte(`{"task":"t1"}`)
		appendAll(t, m, ended)
		step()
		if got := countRules(r.Tracker.List(), StateFiring); got[RuleNoProgress] != 0 {
			t.Errorf("%s did not clear: %v", kind, got)
		}
	}
}

// A held warning keeps when it began: a completion is measured against that,
// and one can be read after ticks that held it.
func TestNoProgressHeldWarningKeepsItsStart(t *testing.T) {
	s, fs := watch(nil, t0, 6*time.Minute, hungUnit)
	if len(fs) != 1 {
		t.Fatalf("setup: %+v", fs)
	}
	began := fs[0].Attrs["since"]
	night := func(at time.Time) UnitNow {
		u := hungUnit(at)
		u.DayPhase = "night"
		return u
	}
	s, fs = watch(s, t0.Add(6*time.Minute+Tick), 3*time.Minute, night)
	if len(fs) != 1 || fs[0].Attrs["since"] != began {
		t.Fatalf("since = %+v, want %v", fs, began)
	}
	late := func(at time.Time) UnitNow {
		u := night(at)
		u.DoneAt = t0.Add(7 * time.Minute)
		return u
	}
	if _, fs = watch(s, t0.Add(9*time.Minute+2*Tick), 0, late); len(fs) != 0 {
		t.Fatalf("a completion during the hold did not clear: %+v", fs)
	}
}

// A retry may move an item before it is first seen. A build's count then holds
// the cells that were right already, which says nothing.
func TestNoProgressCountsARetrysProgressAtFirstSight(t *testing.T) {
	for template, clear := range map[string]bool{"haul": true, "build_blueprint": false} {
		run := func(task string, progress int) func(time.Time) UnitNow {
			return func(at time.Time) UnitNow {
				u := well(at)
				u.Task, u.Template, u.ProgressAt, u.Progress = task, template, t0, progress
				return u
			}
		}
		s, fs := watch(nil, t0, 6*time.Minute, run("a", 0))
		if len(fs) != 1 {
			t.Fatalf("%s setup: %+v", template, fs)
		}
		if _, fs = watch(s, t0.Add(6*time.Minute+Tick), Tick, run("b", 3)); (len(fs) == 0) != clear {
			t.Errorf("%s: %+v, want clear %v", template, fs, clear)
		}
	}
}

func TestNoProgressSmeltingKeepsARaisedWarningsStart(t *testing.T) {
	s, fs := watch(nil, t0, 6*time.Minute, waitingUnit)
	if len(fs) != 1 {
		t.Fatalf("setup: %+v", fs)
	}
	began := fs[0].Attrs["since"]
	if _, fs = watch(s, t0.Add(6*time.Minute+Tick), 18*time.Minute, smeltingUnit); len(fs) != 1 || fs[0].Attrs["since"] != began {
		t.Fatalf("findings = %+v, want since %v", fs, began)
	}
}

// A roll-up is dated by its first finish; the unit worked until its last.
func TestSettleDatesARollUpByItsLastFinish(t *testing.T) {
	last := t0.Add(50 * time.Second)
	payload, _ := json.Marshal(map[string]any{"count": 3, "last": last})
	activity := map[string]UnitNow{"u": {}}
	settle(activity, unitlog.FromAll([]events.Event{{ID: 1, Unit: "u", At: t0, Kind: events.KindTaskRollup, Payload: payload}}))
	if got := activity["u"].DoneAt; !got.Equal(last) {
		t.Fatalf("DoneAt = %s, want %s", got, last)
	}
}

func TestNoProgressSeesEveryCancellation(t *testing.T) {
	s, fs := watch(nil, t0, 6*time.Minute, hungUnit)
	if len(fs) != 1 {
		t.Fatalf("setup: %+v", fs)
	}
	var evs []events.Event
	for i, task := range []string{"t1", "another"} {
		e := stored("u", t0.Add(6*time.Minute), "task_cancelled", "")
		e.ID, e.Payload = int64(i+1), []byte(`{"task":"`+task+`"}`)
		evs = append(evs, e)
	}
	at := t0.Add(6*time.Minute + Tick)
	activity := map[string]UnitNow{"u": well(at)}
	settle(activity, unitlog.FromAll(evs))
	if _, fs = NoProgress(DefaultConfig(), at, s, activity); len(fs) != 0 {
		t.Fatalf("the stalled task's cancellation was lost: %+v", fs)
	}
}

// A craft's count starts from what the unit already holds, so a retry's first
// count is not work done.
func TestARetriedCraftKeepsItsWarningDespiteHeldItems(t *testing.T) {
	retry := func(id string, progress int) func(time.Time) UnitNow {
		return func(at time.Time) UnitNow {
			u := hungUnit(at)
			u.Task, u.Progress = id, progress
			return u
		}
	}
	s, fs := watch(Stalls{}, t0, 6*time.Minute, retry("t1", 2))
	if len(fs) != 1 {
		t.Fatalf("findings = %+v, want the hung craft warned", fs)
	}
	since := s["u"].since
	s, fs = watch(s, t0.Add(6*time.Minute+Tick), time.Minute, retry("t2", 2))
	if len(fs) != 1 || !s["u"].since.Equal(since) {
		t.Fatalf("findings = %+v, stall %+v, want the same warning", fs, s["u"])
	}
	if _, fs = watch(s, t0.Add(7*time.Minute+2*Tick), 0, retry("t2", 3)); len(fs) != 0 {
		t.Errorf("findings = %+v, want cleared by an item crafted", fs)
	}
}
