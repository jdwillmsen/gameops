package insight

import (
	"context"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

func TestIdleUnits(t *testing.T) {
	const m = time.Minute
	due := UnitNow{Online: true, PlanDue: true}
	with := func(change func(*UnitNow)) UnitNow { u := due; change(&u); return u }
	for name, c := range map[string]struct {
		unit  UnitNow
		named bool
	}{
		"work due and nothing done":       {due, true},
		"its queue cannot be read":        {with(func(u *UnitNow) { u.QueueUnknown = true }), true},
		"no plan, or a unit too old":      {with(func(u *UnitNow) { u.PlanDue = false }), false},
		"offline":                         {with(func(u *UnitNow) { u.Online = false }), false},
		"dead":                            {with(func(u *UnitNow) { u.Dead = true }), false},
		"under attack":                    {with(func(u *UnitNow) { u.UnderAttack = true }), false},
		"held or out of service":          {with(func(u *UnitNow) { u.Held = true }), false},
		"without its kit":                 {with(func(u *UnitNow) { u.Degraded = true }), false},
		"running a task":                  {with(func(u *UnitNow) { u.Task = "t" }), false},
		"with a task queued, which is R7": {with(func(u *UnitNow) { u.Waiting = "t" }), false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultConfig()
			var state map[string]idling
			for at := time.Duration(0); at <= 12*m; at += Tick {
				var fs []Finding
				state, fs = IdleUnits(cfg, t0.Add(at), state, map[string]UnitNow{"u": c.unit})
				if len(fs) > 0 && at < cfg.IdleAfter {
					t.Fatalf("named after only %v", at)
				}
				if at == 12*m && (len(fs) == 1) != c.named {
					t.Fatalf("findings = %v, want named %v", fs, c.named)
				}
			}
		})
	}
}

// Empty hauls finish within a poll, so a finish is often all that shows.
func TestIdleUnitsThatKeepFinishingAreNotNamed(t *testing.T) {
	var state map[string]idling
	for at := time.Duration(0); at <= 30*time.Minute; at += Tick {
		now := t0.Add(at)
		u := UnitNow{Online: true, PlanDue: true, PlanDoneAt: now.Truncate(5 * time.Minute)}
		var fs []Finding
		state, fs = IdleUnits(DefaultConfig(), now, state, map[string]UnitNow{"u": u})
		if len(fs) > 0 {
			t.Fatalf("named at %v", at)
		}
	}
}

func TestRunnerNamesAnIdleUnitOnceAndClearsIt(t *testing.T) {
	tr := NewTracker()
	r := NewRunner(events.NewMemory(), tr)
	now := t0
	r.Now = func() time.Time { return now }
	task := ""
	r.Activity = func(context.Context) map[string]UnitNow {
		return map[string]UnitNow{"u": {Online: true, PlanDue: true, Task: task, Seen: now, ProgressAt: now}}
	}
	for ; now.Before(t0.Add(15 * time.Minute)); now = now.Add(Tick) {
		r.Once(context.Background())
	}
	if got := countRules(tr.List(), StateFiring)[RuleIdle]; got != 1 {
		t.Fatalf("R9 firing = %d, want 1", got)
	}
	task = "t"
	r.Once(context.Background())
	if all := tr.List(); len(all) != 1 || all[0].State != StateResolved {
		t.Fatalf("after it took a task: %+v", all)
	}
}

func TestIdleUnitsCountOnlyTimeWatchedAndStartOverOnAFinish(t *testing.T) {
	const m = time.Minute
	due := UnitNow{Online: true, PlanDue: true}
	for name, c := range map[string]struct {
		// skip is a span with no look at all, done when a recorded finish
		// shows.
		skip [2]time.Duration
		done time.Duration
		// first is the earliest the unit may be named.
		first time.Duration
	}{
		"a gap in the looking":   {skip: [2]time.Duration{8 * m, 10 * m}, first: 20 * m},
		"a finish on the record": {done: 6 * m, first: 16 * m},
	} {
		t.Run(name, func(t *testing.T) {
			var state map[string]idling
			var named time.Duration
			for at := time.Duration(0); at <= 25*m && named == 0; at += Tick {
				if at >= c.skip[0] && at < c.skip[1] {
					continue
				}
				u := due
				if c.done > 0 && at >= c.done {
					u.DoneAt = t0.Add(c.done)
				}
				var fs []Finding
				state, fs = IdleUnits(DefaultConfig(), t0.Add(at), state, map[string]UnitNow{"u": u})
				if len(fs) > 0 {
					named = at
				}
			}
			if named < c.first {
				t.Fatalf("named at %v, want no earlier than %v", named, c.first)
			}
		})
	}
}

func TestRunnerLeavesAUnitAnotherRuleNamesOutOfR9(t *testing.T) {
	m := events.NewMemory()
	var evs []events.Event
	for k := range 60 {
		evs = append(evs, stored("u", t0.Add(time.Duration(k)*15*time.Second), "task_failed", "no_axe"))
	}
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	tr := NewTracker()
	r := NewRunner(m, tr)
	now := t0.Add(15 * time.Minute)
	r.Now = func() time.Time { return now }
	r.Activity = func(context.Context) map[string]UnitNow {
		return map[string]UnitNow{"u": {Online: true, PlanDue: true, Seen: now}}
	}
	for end := now.Add(12 * time.Minute); now.Before(end); now = now.Add(Tick) {
		r.Once(context.Background())
	}
	got := countRules(tr.List(), StateFiring)
	if got[RuleZeroSuccess] != 1 || got[RuleIdle] != 0 {
		t.Fatalf("firing = %v, want R1 and no R9", got)
	}
}
