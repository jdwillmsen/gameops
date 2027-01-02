package main

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/offboard"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/proxy"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
)

// drainStepEvery is how often each draining unit is moved on.
const drainStepEvery = 5 * time.Second

// draining reports a unit being taken out of service.
func draining(life *lifecycle.Tracker) func(string) bool {
	return func(id string) bool {
		r, ok := life.Get(id)
		return ok && r.Draining() != nil
	}
}

// busyFor is the units the job scheduler gives no step to: the held ones,
// which get no task at all, and the draining ones, which are handed only the
// return.
func busyFor(held, out func(string) bool) func(string) bool {
	return func(id string) bool { return held != nil && held(id) || out != nil && out(id) }
}

// returnChests is the chests of a world's return place, none when the world
// declares no such place.
func returnChests(units *registry.Registry, world *atomic.Pointer[ledger.Ledger]) func(context.Context, string) ([]offboard.Chest, error) {
	return func(ctx context.Context, id string) ([]offboard.Chest, error) {
		w, ok := units.Snapshot().World(id)
		if !ok || w.ReturnPlace == "" {
			return nil, nil
		}
		l := world.Load()
		if l == nil {
			return nil, errors.New("the places are not loaded yet")
		}
		p, ok, err := (*l).Place(ctx, w.ReturnPlace)
		if err != nil || !ok {
			return nil, err
		}
		return offboard.ChestsOf(p.Box), nil
	}
}

// offboarderFor moves draining units on, and keeps them out of their squads.
func offboarderFor(life *lifecycle.Tracker, store work.Store, squads *squad.Store, poller *telemetry.Poller, units *registry.Registry, world *atomic.Pointer[ledger.Ledger], cameras *proxy.Proxy, alertEngine *alerts.Engine, plots *offboard.Plots, log *logging.Logger) *offboard.Controller {
	squads.SetAway(draining(life))
	c := &offboard.Controller{
		Tracker: life, Work: store, Chests: returnChests(units, world),
		Fighting: squads.Fighting, Plots: plots, Log: log, Cameras: cameras,
		Holding: func(unit string) (offboard.Holding, bool) {
			if poller == nil {
				return offboard.Holding{}, false
			}
			l, ok := poller.Live(unit)
			return offboard.HoldingOf(l), ok
		},
	}
	if units != nil {
		c.Declared = func() []offboard.Declared {
			var out []offboard.Declared
			for _, u := range units.Snapshot().Roster.Units() {
				out = append(out, offboard.Declared{ID: u.ID, World: u.World, Retire: u.Retire, Stopped: u.Stopped})
			}
			return out
		}
	}
	if poller != nil {
		c.Reporting = func(unit string) bool {
			l, ok := poller.Live(unit)
			return ok && l.Online
		}
	}
	if alertEngine != nil {
		c.Alerts = func(unit string, now time.Time) {
			alertEngine.ResolveUnit(unit, "retired", now)
		}
		alertEngine.Offboarded = func(id string) bool {
			r, ok := life.Get(id)
			return ok && (r.Parked || r.State == lifecycle.Retired)
		}
	}
	return c
}

// mountDrain gives the unit routes the drain signal and serves the operator's
// drain routes.
func mountDrain(mux *http.ServeMux, api *work.API, c *offboard.Controller, gate work.Gate, notify func(string), log *logging.Logger) {
	api.Signal = c.Signal
	api.Draining = draining(c.Tracker)
	c.Wake = func(unit string) {
		api.Wake(unit)
		notify(unit)
	}
	(&offboard.API{Tracker: c.Tracker, Waiting: c.Waiting, Chests: c.Chests, Holding: c.Holding, Fighting: c.Fighting, Retiring: c.Retiring, Wake: c.Wake, Log: log}).MountOperator(mux, gate)
}

// drainErrors logs what stops a drain once for as long as it stays the same.
func drainErrors(log *logging.Logger) func(error) {
	var last string
	return func(err error) {
		if s := err.Error(); s != last {
			last = s
			log.Warn("drain_step_failed", logging.Fields{"error": s})
		}
	}
}
