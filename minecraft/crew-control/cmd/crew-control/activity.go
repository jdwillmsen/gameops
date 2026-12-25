package main

import (
	"context"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// unitActivity is what the no-progress rule reads about each unit. The queue
// is read only for a connected unit with nothing running, and a queue that
// cannot be read counts as empty.
func unitActivity(ctx context.Context, snap []telemetry.Status, progress map[string]time.Time,
	record func(string) (lifecycle.Record, bool), open func(context.Context, string) ([]work.Item, error)) map[string]insight.UnitNow {
	out := make(map[string]insight.UnitNow, len(snap))
	for _, s := range snap {
		u := insight.UnitNow{Online: s.Online, Dead: s.Dead, UnderAttack: s.UnderAttack, Health: s.Health, DayPhase: s.DayPhase, Seen: s.Seen}
		if r, ok := record(s.ID); ok {
			u.Held = r.Held() || !r.State.InService()
			u.Degraded = r.Degraded != ""
		}
		switch {
		case s.Task != nil:
			u.Task, u.Template, u.ProgressAt = s.Task.ID, s.Task.Template, progress[s.ID]
		case s.Online:
			// Newest first, so the last match has waited longest.
			items, err := open(ctx, s.ID)
			if err != nil {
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
