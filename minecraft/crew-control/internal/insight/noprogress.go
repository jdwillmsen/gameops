package insight

import (
	"slices"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

// RuleNoProgress is R7. R5 is spoken for.
const RuleNoProgress = "R7"

// UnitNow is one unit as crew-control sees it at this moment. A field nobody
// could read is left zero, and every zero reads as a reason to stay quiet.
type UnitNow struct {
	Online, Dead bool
	// Held is a unit that is to be handed no work, or is leaving service.
	Held bool
	// Degraded is a unit working without its kit, which lifecycle reports.
	Degraded    bool
	UnderAttack bool
	Health      *float32
	DayPhase    string
	// Seen is the last poll the unit answered.
	Seen time.Time
	// Gone is a unit known not to be running anything: declared stopped, or
	// counted offline.
	Gone bool
	// Task and Template are the running task, both empty when it has none.
	Task, Template string
	// Skill is the step of the task in hand, empty from a unit that does not
	// say.
	Skill    string
	Progress int
	// ProgressAt is when the running task's counter last changed or the unit
	// last moved.
	ProgressAt time.Time
	// Waiting is the oldest task queued for the unit that it has not started.
	Waiting string
	// Blocked is a running task that itself says what holds it up.
	Blocked bool
	// QueueUnknown is a queue that could not be read just now.
	QueueUnknown bool
	// DoneAt is when the unit last completed a task, and Cancelled the tasks
	// cancelled on it.
	DoneAt    time.Time
	Cancelled []string
	// PlanDue is a unit that says its standing plan has work to do now, and
	// PlanDoneAt when it was last seen to have finished a task, which counts
	// the ones too short to be recorded as events.
	PlanDue    bool
	PlanDoneAt time.Time
}

// stillByDesign are the templates that stand or wait for as long as they are
// meant to.
var stillByDesign = map[string]bool{"follow": true, "shelter": true, "use_bed": true}

// uncounted are the templates with no counter, the walks and the chains, where
// moving is the only progress to see.
var uncounted = map[string]bool{
	"goto": true, "come": true, "return_home": true,
	"bootstrap": true, "iron_age": true, "enchanting_table": true,
}

const (
	// stallGap is the longest the rule may go without looking and still call a
	// stall continuous.
	stallGap = time.Minute
	// retryGap is how long a failed task may take to be tried again: several
	// times the half minute a unit's plan and a redelivery wait.
	retryGap = 2 * time.Minute
)

// stall is one unit getting nowhere. It outlives the task it began on, so that
// each retry of the same work is not a warning of its own.
type stall struct {
	since, last time.Time
	firing      bool
	// task and template are the latest attempt, empty while none has started.
	task, template string
	// retried is a task that began during the stall. Walking to where the last
	// one stuck is not progress, so only its counter is.
	retried  bool
	progress int
	movedAt  time.Time
	// lost is when the attempt went with nothing queued after it.
	lost time.Time
	// smelting is when the unit was first seen at a furnace, zero otherwise.
	smelting time.Time
	detail   string
}

// Stalls is what R7 carries from one tick to the next. It starts empty, so a
// restarted controller has to watch a unit for the whole threshold again.
type Stalls map[string]stall

// attempt folds the running task into s. A new one of the same kind carries the
// stall on; progress and other work both start afresh.
func attempt(s stall, seen bool, now time.Time, u UnitNow, pass bool) stall {
	fresh := stall{since: now, task: u.Task, template: u.Template, progress: u.Progress, movedAt: u.ProgressAt}
	switch {
	// Starting queued work nobody was warned about yet is not a retry.
	case !seen || (s.template != "" && s.template != u.Template) || (s.task == "" && !s.firing):
		return fresh
	case s.task != u.Task:
		// A new task counts from nothing, so a count already there is work
		// done. A build's also holds the cells it found right, and a craft's
		// the items the unit already had.
		if u.Progress > 0 && u.Template != "build_blueprint" && u.Template != "craft" {
			return fresh
		}
		s.task, s.template, s.retried = u.Task, u.Template, true
		s.progress, s.movedAt = u.Progress, u.ProgressAt
		return s
	}
	moved := !u.ProgressAt.Equal(s.movedAt) && (!s.firing || !pass) && (!s.retried || uncounted[u.Template])
	if moved || u.Progress > s.progress {
		return fresh
	}
	s.movedAt = u.ProgressAt
	return s
}

// follow is the stall a unit is in now, if any, given the one it was in.
func follow(cfg Config, now time.Time, s stall, seen bool, u UnitNow) (stall, bool) {
	seen = seen && now.Sub(s.last) <= stallGap
	if seen && (u.DoneAt.After(s.since) || (s.task != "" && slices.Contains(u.Cancelled, s.task))) {
		seen = false
	}
	if !seen {
		s = stall{since: now}
	}
	pass := passing(cfg, now, u)
	switch {
	case !u.Online || u.Dead || u.Held || u.Degraded || u.Blocked:
		return stall{}, false
	case u.Task != "":
		if u.ProgressAt.IsZero() || stillByDesign[u.Template] || !unitlog.KnownTemplate(u.Template) {
			return stall{}, false
		}
		s = attempt(s, seen, now, u, pass)
		s.lost, s.detail = time.Time{}, u.Template+" is running but has made no progress"
	case u.Waiting != "":
		s.lost, s.detail = time.Time{}, "work is queued and the unit has not started it"
	case u.QueueUnknown && seen && s.firing:
	case seen && s.task != "":
		if s.lost.IsZero() {
			s.lost = now
		}
		if now.Sub(s.lost) > retryGap {
			return stall{}, false
		}
	default:
		return stall{}, false
	}
	s.last = now
	if !smelting(u) {
		s.smelting = time.Time{}
	} else if s.smelting.IsZero() {
		s.smelting = now
	}
	// The furnace's limit runs on through the nights, which come round sooner
	// than it ends, and leaves the next step a whole threshold.
	due := cfg.StallAfter
	if !s.smelting.IsZero() {
		due = cfg.SmeltAfter
		if now.Sub(s.smelting) < cfg.SmeltAfter {
			pass = true
		} else if !s.firing {
			s.since = s.smelting
		}
	}
	switch {
	case s.firing || !s.lost.IsZero():
	case pass:
		s.since = now
	case now.Sub(s.since) >= due:
		s.firing = true
	}
	return s, true
}

// smelting is a unit that may be waiting on a furnace, which counts nothing
// until the result is collected. A unit too old to name its skill is taken to
// be, on a smelt task.
func smelting(u UnitNow) bool {
	if u.Task == "" {
		return false
	}
	return u.Skill == "smelt" || (u.Skill == "" && u.Template == "smelt")
}

// passing is a reason to expect no progress just now that says nothing about
// whether an earlier stall is over. A unit rests below cfg.StallHealth and may
// shelter from dusk to dawn.
func passing(cfg Config, now time.Time, u UnitNow) bool {
	return u.UnderAttack || u.Health == nil || *u.Health < cfg.StallHealth ||
		u.DayPhase == "" || u.DayPhase == "dusk" || u.DayPhase == "night" ||
		now.Sub(u.Seen) > cfg.StallPollAge
}

// NoProgress is R7: work running or waiting, and nothing moving for
// cfg.StallAfter, or for cfg.SmeltAfter at a furnace. A passing reason restarts
// the clock, but holds a warning already raised, even through movement, so that
// it does not come and go with each night. The findings carry no evidence; the
// caller has the events.
func NoProgress(cfg Config, now time.Time, prev Stalls, units map[string]UnitNow) (Stalls, []Finding) {
	next := Stalls{}
	var out []Finding
	names := make([]string, 0, len(units))
	for u := range units {
		names = append(names, u)
	}
	slices.Sort(names)
	for _, name := range names {
		old, seen := prev[name]
		s, ok := follow(cfg, now, old, seen, units[name])
		if !ok {
			continue
		}
		next[name] = s
		if s.firing {
			out = append(out, Finding{Rule: RuleNoProgress, Unit: name, Severity: SevWarn, Detail: s.detail,
				Attrs: map[string]any{"since": s.since.UTC()}})
		}
	}
	return next, out
}

// uncovered drops the R7 findings another rule already speaks for: the unit
// has a finding of its own other than R8, which outlasts the drops, or the whole fleet slowed together.
func uncovered(stalled, others []Finding) []Finding {
	named := map[string]bool{}
	for _, f := range others {
		if f.Rule == RuleCommonMode {
			return nil
		}
		if f.Rule != RuleReconnects {
			named[f.Unit] = true
		}
	}
	return slices.DeleteFunc(stalled, func(f Finding) bool { return named[f.Unit] })
}

// stallEvidence is the start of the stalled task, or failing that the last
// thing the unit did with any task.
func stallEvidence(es []unitlog.Event, unit, task string) []int64 {
	var last []int64
	for _, e := range es {
		if e.Unit != unit {
			continue
		}
		switch e.Kind {
		case unitlog.KindTaskStarted:
			if task != "" && e.Task == task {
				return []int64{e.ID}
			}
			last = []int64{e.ID}
		case unitlog.KindTaskDone, unitlog.KindTaskFailed, unitlog.KindTaskRollup:
			last = []int64{e.ID}
		}
	}
	return last
}
