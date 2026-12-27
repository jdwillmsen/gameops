package main

import (
	"context"
	"errors"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// queuePass bounds all of one tick's queue reads together. Past it the rule
// would take the next tick to follow a gap and drop what it had raised.
var queuePass = 20 * time.Second

// queueWarnEvery spaces the log lines about one unit's unread queue: a database
// that is away fails every read on every tick.
var queueWarnEvery = 5 * time.Minute

// warnUnread logs the queue reads that fail, which the rules skip silently.
// Calls must not overlap.
func warnUnread(open func(context.Context, string) ([]work.Item, error),
	log *logging.Logger) func(context.Context, string) ([]work.Item, error) {
	warned := map[string]time.Time{}
	return func(ctx context.Context, unit string) ([]work.Item, error) {
		items, err := open(ctx, unit)
		// A cancelled read is crew-control shutting down.
		if err != nil && !errors.Is(err, context.Canceled) && time.Since(warned[unit]) >= queueWarnEvery {
			warned[unit] = time.Now()
			log.Warn("work_queue_unread", logging.Fields{"unit": unit, "error": err.Error(),
				"effect": "queued work is not seen while the queue cannot be read"})
		}
		return items, err
	}
}

// unitActivity is what the no-progress rule reads about each unit. The queue
// is read only for a connected unit with nothing running, and a queue that
// cannot be read is marked unknown.
func unitActivity(ctx context.Context, snap []telemetry.Status, progress map[string]time.Time,
	record func(string) (lifecycle.Record, bool), open func(context.Context, string) ([]work.Item, error)) map[string]insight.UnitNow {
	ctx, cancel := context.WithTimeout(ctx, queuePass)
	defer cancel()
	out := make(map[string]insight.UnitNow, len(snap))
	for _, s := range snap {
		u := insight.UnitNow{Online: s.Online, Dead: s.Dead, UnderAttack: s.UnderAttack, Health: s.Health, DayPhase: s.DayPhase, Seen: s.Seen, Gone: s.Stopped || s.Lost}
		if r, ok := record(s.ID); ok {
			u.Held = r.Held() || !r.State.InService()
			u.Degraded = r.Degraded != ""
		}
		switch {
		case s.Task != nil:
			u.Task, u.Template, u.ProgressAt = s.Task.ID, s.Task.Template, progress[s.ID]
			u.Skill, u.Progress = s.Task.Skill, s.Task.Progress
			u.Blocked = s.Task.Waiting != ""
		case s.Online:
			// Newest first, so the last match has waited longest.
			items, err := open(ctx, s.ID)
			if err != nil {
				u.QueueUnknown = true
				break
			}
			for _, it := range items {
				if it.Kind == work.KindTask && (it.State == work.Queued || it.State == work.Delivered) {
					u.Waiting = it.ID.String()
				}
			}
		}
		out[s.ID] = u
	}
	return out
}

// addPlans adds what each unit says of its standing plan.
func addPlans(units map[string]insight.UnitNow, live func(string) (telemetry.Live, bool)) {
	for id, u := range units {
		if l, ok := live(id); ok {
			u.PlanDue, u.PlanDoneAt = l.PlanDue, l.DoneAt
			units[id] = u
		}
	}
}
