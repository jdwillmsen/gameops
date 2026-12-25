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
	// Task and Template are the running task, both empty when it has none.
	Task, Template string
	// ProgressAt is when the running task's counter last changed or the unit
	// last moved.
	ProgressAt time.Time
	// Waiting is the oldest task queued for the unit that it has not started.
	Waiting string
}

// stillByDesign are the templates that stand or wait for as long as they are
// meant to.
var stillByDesign = map[string]bool{"follow": true, "shelter": true, "use_bed": true}

// stallGap is the longest the rule may go without looking and still call a
// stall continuous.
const stallGap = time.Minute

type stall struct {
	key         string
	since, last time.Time
	firing      bool
}

// Stalls is what R7 carries from one tick to the next. It starts empty, so a
// restarted controller has to watch a unit for the whole threshold again.
type Stalls map[string]stall

// stallKey names what a unit is failing to get on with, so that any progress,
// a move or a different task is a different key. Empty means there is nothing
// it should be doing.
func stallKey(u UnitNow) string {
	switch {
	case !u.Online || u.Dead || u.Held || u.Degraded:
		return ""
	case u.Task != "":
		if u.ProgressAt.IsZero() || stillByDesign[u.Template] || !unitlog.KnownTemplate(u.Template) {
			return ""
		}
		return "run/" + u.Task + "/" + u.ProgressAt.UTC().Format(time.RFC3339Nano)
	case u.Waiting != "":
		return "wait/" + u.Waiting
	}
	return ""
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
// cfg.StallAfter. A passing reason restarts that clock, but holds a warning
// already raised so that it does not come and go with each night. The findings
// carry no evidence; the caller has the events.
func NoProgress(cfg Config, now time.Time, prev Stalls, units map[string]UnitNow) (Stalls, []Finding) {
	next := Stalls{}
	var out []Finding
	names := make([]string, 0, len(units))
	for u := range units {
		names = append(names, u)
	}
	slices.Sort(names)
	for _, name := range names {
		u := units[name]
		key := stallKey(u)
		if key == "" {
			continue
		}
		s := prev[name]
		if s.key != key || now.Sub(s.last) > stallGap {
			s = stall{key: key, since: now}
		}
		s.last = now
		if passing(cfg, now, u) {
			if !s.firing {
				continue
			}
		} else if now.Sub(s.since) >= cfg.StallAfter {
			s.firing = true
		}
		next[name] = s
		if !s.firing {
			continue
		}
		detail := "work is queued and the unit has not started it"
		if u.Task != "" {
			detail = u.Template + " is running but has made no progress"
		}
		out = append(out, Finding{Rule: RuleNoProgress, Unit: name, Severity: SevWarn, Detail: detail,
			Attrs: map[string]any{"since": s.since.UTC()}})
	}
	return next, out
}

// uncovered drops the R7 findings another rule already speaks for: the unit
// has a finding of its own, or the whole fleet slowed together.
func uncovered(stalled, others []Finding) []Finding {
	named := map[string]bool{}
	for _, f := range others {
		if f.Rule == RuleCommonMode {
			return nil
		}
		named[f.Unit] = true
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
