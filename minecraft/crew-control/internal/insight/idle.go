package insight

import (
	"maps"
	"slices"
	"time"
)

// RuleIdle is R9.
const RuleIdle = "R9"

// idling is how long one unit has had work due and nothing to show for it, as
// watched, and when it was last looked at.
type idling struct{ since, last time.Time }

// IdleUnits is R9: a unit whose standing plan has work due, with nothing
// running or queued and nothing finished for IdleAfter. No other rule sees a
// unit that simply is not working: it fails nothing and holds no task.
//
// A unit with no plan, or one that does not say, is never named. A queue that
// cannot be read does not excuse the unit, because R7 stays quiet then and
// nothing else would name it.
func IdleUnits(cfg Config, now time.Time, prev map[string]idling, units map[string]UnitNow) (map[string]idling, []Finding) {
	next := map[string]idling{}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(units)) {
		u := units[name]
		if !u.PlanDue || !u.Online || u.Dead || u.UnderAttack || u.Held || u.Degraded || u.Task != "" || u.Waiting != "" {
			continue
		}
		s, ok := prev[name]
		if !ok || now.Sub(s.last) > stallGap || u.DoneAt.After(s.since) || u.PlanDoneAt.After(s.since) {
			s.since = now
		}
		s.last = now
		next[name] = s
		if now.Sub(s.since) >= cfg.IdleAfter {
			out = append(out, Finding{Rule: RuleIdle, Unit: name, Severity: SevWarn,
				Detail: "its plan has work due, and it has run and finished nothing for a while",
				Attrs:  map[string]any{"since": s.since.UTC()}})
		}
	}
	return next, out
}
