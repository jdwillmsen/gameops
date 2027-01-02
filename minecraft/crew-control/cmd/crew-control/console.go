package main

import (
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/appearance"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/capacity"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/detail"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/explain"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/explorer"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/export"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/heat"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/invhistory"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/metrics"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/offboard"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/promquery"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/proxy"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/replay"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

// wiring is what the HTTP handler is put together from. It is apart from main
// so that a test drives the same routes, with the same visibility rules.
type wiring struct {
	units      *registry.Registry
	poller     *telemetry.Poller
	saves      detail.Source
	operators  *auth.Auth
	log        *logging.Logger
	store      *work.Lazy
	squads     *squad.Store
	unitAuth   *unitauth.Auth
	offboarder *offboard.Controller
	cameras    *proxy.Proxy
	// held says which units are handed no work.
	held      func(string) bool
	life      *lifecycle.Tracker
	eventLog  *events.Lazy
	recorder  *events.Writer
	world     *atomic.Pointer[ledger.Ledger]
	sched     *atomic.Pointer[jobs.Scheduler]
	heatmap   *heat.Store
	positions *replay.Fallback
	auditPool *atomic.Pointer[pgxpool.Pool]
	alerts    *alerts.Engine
	insights  *insight.Tracker
	fleet     *metrics.Fleet
	claims    *claimStore
}

// handler builds every route. extra mounts see the router last.
func (w wiring) handler(extra ...func(*http.ServeMux)) http.Handler {
	units, poller, saves, operators, log := w.units, w.poller, w.saves, w.operators, w.log
	store, squadStore, unitAuth, offboarder, life := w.store, w.squads, w.unitAuth, w.offboarder, w.life
	eventLog, recorder, world, sched := w.eventLog, w.recorder, w.world, w.sched
	heatmap, positions, auditPool := w.heatmap, w.positions, w.auditPool
	alertEngine, insights, fleet, held := w.alerts, w.insights, w.fleet, w.held

	view := scope.Func(scopeSource(units, life, func(r *http.Request) bool {
		_, ok := operators.Operator(r)
		return ok
	}).Of)
	poller.Scope = view
	heatmap.Scope = view

	mounts := []func(*http.ServeMux){operators.Mount, func(mux *http.ServeMux) {
		api, squadMount := mountUnitRoutes(mux, store, squadStore, units, unitAuth, poller.PublishWork)
		api.MountOperator(mux, operators)
		units.MountWorlds(mux, func(r *http.Request) bool {
			_, ok := operators.Operator(r)
			return ok
		}, func() map[string]bool { return onlineUnits(poller) })
		squadMount.Visible = func(r *http.Request) func(string) bool { return view(r).Unit }
		api.Held = held
		mountDrain(mux, api, offboarder, operators, poller.PublishWork, log)
		mountClaims(api, w.claims, units, life, log)
		(&lifecycle.API{Tracker: life, History: eventLog.Query, Visible: func(r *http.Request, world string) bool {
			w, ok := units.Snapshot().World(world)
			if _, signedIn := operators.Operator(r); signedIn {
				return true
			}
			return ok && w.Visibility == registry.VisibilityPublic
		}}).Mount(mux, operators)
		(&lifecycle.UnitAPI{Tracker: life, Log: log, Wake: api.Wake, OnHello: w.claims.said, Declared: func(id string) (lifecycle.Declaration, bool) {
			return declarationOf(units.Snapshot(), id)
		}}).Mount(api)
		api.OnSeen = observeSeen(world, log)
		api.Role = unitRole(poller)
		// Wired as a no-op: the builds jobs that compare an observation
		// to a blueprint replace this without touching the routes.
		api.OnBlocks = func(string, uuid.UUID, work.Blocks) {}
		api.OnTerminal = chainWake(api.OnTerminal, sched)
		api.OnUnitEvent = unitEventSink(recorder, time.Now, unitWorld(units, life))
		api.OnPoll = func(unit, session, phase, degraded string) {
			life.Beat(unit, events.CleanSession(session), lifecycle.Phase(phase), lifecycle.Code(degraded), time.Now())
		}
		squadMount.MountOperator(mux, squadGate{operators})

		alertAPI := alerts.NewAPI(alertEngine)
		alertAPI.Scope = view
		alertAPI.MountOperator(mux, operators)

		poller.SetWorkSource(api.Feed)
		events.NewAPI(eventLog).MountOperator(mux, operators)
		appearance.Mount(mux, appearance.NewStore(dataDir()), operators, log)
		explore := explorer.NewAPI(explorer.StoreSource{Store: eventLog}, explorer.NewMemoryViews(), operators)
		explore.Units = life
		explore.Scope = view
		explore.Mount(mux)
		heatmap.MountOperator(mux, operators, units.Has)
		replayAPI := replay.NewAPI(positions)
		replayAPI.Scope = view
		replayAPI.MountOperator(mux, operators, units.Has)
		explainAPI := explain.NewAPI(eventLog)
		explainAPI.Scope = view
		explainAPI.Mount(mux, operators)
		export.NewAPI(eventLog, exportAudit(log, auditPool)).MountOperator(mux, operators)
		invhistory.NewAPI(eventLog, units.Has).Mount(mux, operators)
		capacityAPI := capacity.NewAPI(eventLog)
		capacityAPI.Scope = view
		capacityAPI.Mount(mux, operators)
		insightAPI := insight.NewAPI(insights)
		insightAPI.Scope = view
		insightAPI.Mount(mux, operators)
		promquery.New(os.Getenv("PROMETHEUS_URL"), units.Has, log).MountOperator(mux, operators)
		ledger.NewAPI(func() ledger.Ledger {
			if l := world.Load(); l != nil {
				return *l
			}
			return nil
		}).MountOperator(mux, operators)
		jobAPI := jobs.NewAPI(func() (ledger.Ledger, *jobs.Scheduler) {
			l := world.Load()
			if l == nil {
				return nil, nil
			}
			return *l, sched.Load()
		}, poller.PublishJobs)
		jobAPI.MountOperator(mux, operators)
		poller.SetJobsSource(jobAPI.Feed)
	}, mountMetrics(fleet)}
	return hideUnits(newHandlerCameras(units, poller, saves, operators.Operator, log, w.cameras, append(mounts, extra...)...), units, view)
}
