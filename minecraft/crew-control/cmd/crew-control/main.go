// Command crew-control serves the public console for the Crew units, proxies
// an allow-list of each unit's camera routes, and queues the work that
// signed-in operators give the units.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/alerts"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/appearance"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/capacity"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/console"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/detail"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/dimension"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/explain"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/explorer"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/export"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/gather"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/heat"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/insight"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/invhistory"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/jobs"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/metrics"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/promquery"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/proxy"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/prune"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/replay"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/worldcol"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
)

// Stamped by the Dockerfile at build time.
var version = "dev"

const (
	shutdownTimeout = 10 * time.Second
	pollEvery       = time.Second

	pruneAfter = 30 * 24 * time.Hour
	pruneEvery = 24 * time.Hour
	// pruneRetry is the wait after a pass that failed, so one bad night does
	// not leave a day of rows past retention.
	pruneRetry     = time.Hour
	connectTimeout = 5 * time.Second
	maxRetryWait   = 30 * time.Second

	// worldReadTimeout bounds one read of the world save behind the unit
	// detail view; an operator's request waits it out, no longer.
	worldReadTimeout = 10 * time.Second
	defaultWorldView = "/tmp/crew-worldview"
)

func main() {
	log := logging.New(os.Getenv("LOG_LEVEL"))

	units, err := registry.Open(os.Getenv("CREW_REGISTRY_FILE"), os.Getenv("CREW_UNITS"), log)
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "0.0.0.0:8080"
	}

	poller := telemetry.NewPoller(units, &http.Client{}, pollEvery)

	dsn, err := postgresDSN()
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	xboxLogin, err := auth.XboxConfigFromEnv(os.Getenv)
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	operators, err := auth.New(auth.Config{
		Xbox:       xboxLogin,
		Origin:     os.Getenv("PUBLIC_ORIGIN"),
		DataDir:    dataDir(),
		Operators:  os.Getenv("CREW_OPERATORS"),
		InvitesDir: os.Getenv("CREW_INVITES_DIR"),
		Log:        log,
	})
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	if xboxLogin.Enabled && !operators.Enabled() {
		log.Warn("xbox_login_ignored", logging.Fields{"effect": "sign-in is off, so Xbox sign-in is too; set PUBLIC_ORIGIN and CREW_OPERATORS"})
	}
	if !operators.Enabled() {
		log.Warn("auth_disabled", logging.Fields{"effect": "no /auth routes; every command route answers 401; set PUBLIC_ORIGIN and CREW_OPERATORS"})
	}
	places, err := ledger.ParseSeed(os.Getenv("CREW_PLACES"))
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	// The ledger's ids are not yet told apart by world, so only a single
	// world's places can seed it, and only once: seeding removes what it
	// does not list, which a later edit of the file must not do unasked.
	if ws := units.Snapshot().Worlds; places == nil && len(ws) == 1 {
		places = ws[0].Places
	}
	saves, err := saveSource(log)
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	store := &work.Lazy{}
	// Set once the backend is ready; until then reports cannot be applied
	// either, so there is nothing for it to miss.
	var world atomic.Pointer[ledger.Ledger]
	// Set with the store; a report that finishes work before then has no job
	// to wake, and the scheduler's first tick reads the store anyway.
	var sched atomic.Pointer[jobs.Scheduler]
	// The event history is filled from the poller. It never goes dark: until
	// the database answers, and whenever it stops, a bounded memory store
	// serves and the metric says so.
	eventFallback := events.NewFallback(log)
	eventLog := &events.Lazy{}
	eventLog.Set(eventFallback)
	recorder := events.NewWriter(eventLog, log)
	ids := make([]string, 0, len(units.Units()))
	for _, u := range units.Units() {
		ids = append(ids, u.ID)
	}
	fleet := metrics.New(ids, metrics.ForRoster(units))
	fleet.WatchEventStore(eventFallback)
	fleet.WatchPrune()
	fleet.WatchRegistry(units.Valid)
	fleet.WatchHistory(func() bool { return closed(units.HistoryRead()) })
	units.OnChange(func(s *registry.Snapshot) { fleet.SetRoster(s.Roster.Units()) })
	alertCfg, err := alerts.ParseConfig(os.Getenv("CREW_ALERTS"))
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	alertEngine := alertsFor(units, alertCfg, time.Now())
	life := lifecycle.New(func(c lifecycle.Change) {
		units.Record(historyOf(c))
		recorder.Add(lifecycle.Event(c), events.Hint{})
	})
	// A failed or not yet ready unit is handed no work, by its own poll or by
	// the job scheduler.
	held := func(id string) bool {
		r, ok := life.Get(id)
		return ok && r.Held()
	}
	alertEngine.Failed = func(id string) (string, bool) {
		r, ok := life.Get(id)
		return r.Reason, ok && r.Exhausted()
	}
	alertEngine.Degraded = func(id string) (string, bool) {
		r, ok := life.Get(id)
		// A failed unit is not working at all, whatever it last went without.
		return r.Degraded, ok && r.Degraded != "" && r.State != lifecycle.Failed
	}
	inventory := invhistory.NewTracker()
	gathered := gather.NewTracker()
	heatmap := heat.New()
	heatmap.OnDrop = func(p telemetry.Position) { fleet.PositionDropped(metrics.StoreHeat, p) }
	poller.OnPoll = func(now time.Time, states []telemetry.UnitState) {
		fleet.ObservePoll(now, states)
		snap := poller.Snapshot()
		tickLifecycle(now, life, units, poller)
		alertEngine.Poll(now, snap, states)
		ids := make([]string, len(states))
		for i, s := range states {
			ids[i] = s.ID
		}
		for _, id := range ids {
			lv, _ := poller.Live(id)
			if ev, ok := inventory.Observe(now, id, lv.Online, lv.Inventory); ok {
				recorder.Add(ev, events.Hint{})
			}
		}
		recordGathering(now, ids, gathered, fleet, heatmap, snap, poller.Positions(), poller.Live)
	}
	poller.OnEvents = func(batch []telemetry.Born) {
		fleet.Observe(batch)
		alertEngine.Observe(batch)
		for _, b := range batch {
			recorder.Add(bornEvent(b))
		}
	}
	storeReady := make(chan struct{})
	var readyOnce sync.Once
	store.OnReady(func() {
		poller.PublishAllWork()
		readyOnce.Do(func() { close(storeReady) })
	})
	unitAuth := unitAuthFromEnv(units, log)
	// Squad state is in-memory only and rebuilt from units' hellos, so
	// unlike the work store it is ready the moment the process is.
	squadStore := squad.NewStore()
	insights := insight.NewTracker()
	view := scope.Func(scopeSource(units, life, func(r *http.Request) bool {
		_, ok := operators.Operator(r)
		return ok
	}).Of)
	poller.Scope = view
	heatmap.Scope = view
	offboarder := offboarderFor(life, store, squadStore, poller, units, &world)

	// No WriteTimeout: it would cut the camera websocket and the status
	// stream, which are long-lived by design.
	// Shutdown waits for active requests, and an SSE stream never ends on its
	// own; cancelling the base context when shutdown starts ends them at once.
	streamCtx, endStreams := context.WithCancel(context.Background())
	defer endStreams()
	// Like the event history, replay never goes dark: memory serves until
	// the database answers.
	positions := replay.NewFallback(log)
	var auditPool atomic.Pointer[pgxpool.Pool]
	srv := &http.Server{
		Addr: addr,
		Handler: hideUnits(newHandler(units, poller, saves, operators.Operator, log, operators.Mount, func(mux *http.ServeMux) {
			api, squadMount := mountUnitRoutes(mux, store, squadStore, units, unitAuth, poller.PublishWork)
			api.MountOperator(mux, operators)
			units.MountWorlds(mux, func(r *http.Request) bool {
				_, ok := operators.Operator(r)
				return ok
			}, func() map[string]bool { return onlineUnits(poller) })
			squadMount.Visible = func(r *http.Request) func(string) bool { return view(r).Unit }
			api.Held = held
			mountDrain(mux, api, offboarder, operators, poller.PublishWork, log)
			(&lifecycle.API{Tracker: life, History: eventLog.Query, Visible: func(r *http.Request, world string) bool {
				w, ok := units.Snapshot().World(world)
				if _, signedIn := operators.Operator(r); signedIn {
					return true
				}
				return ok && w.Visibility == registry.VisibilityPublic
			}}).Mount(mux)
			(&lifecycle.UnitAPI{Tracker: life, Log: log, Wake: api.Wake, Declared: func(id string) (lifecycle.Declaration, bool) {
				return declarationOf(units.Snapshot(), id)
			}}).Mount(api)
			api.OnSeen = observeSeen(&world, log)
			api.Role = unitRole(poller)
			// Wired as a no-op: the builds jobs that compare an observation
			// to a blueprint replace this without touching the routes.
			api.OnBlocks = func(string, uuid.UUID, work.Blocks) {}
			api.OnTerminal = chainWake(api.OnTerminal, &sched)
			api.OnUnitEvent = unitEventSink(recorder, time.Now)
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
			explain.NewAPI(eventLog).Mount(mux, operators)
			export.NewAPI(eventLog, exportAudit(log, &auditPool)).MountOperator(mux, operators)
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
		}, mountMetrics(fleet)), units, view),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return streamCtx },
	}
	srv.RegisterOnShutdown(endStreams)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go heatmap.Run(ctx, poller, heatEvery(log))
	positionRecorder := replay.NewRecorder(positions)
	positionRecorder.OnDrop = func(p telemetry.Position) { fleet.PositionDropped(metrics.StoreReplay, p) }
	go positionRecorder.Run(ctx, poller, replay.DefaultEvery)

	release := releaserFor(units, log)
	go release.Run(ctx, store, sched.Load)
	go units.Run(ctx, registry.ReloadEvery)
	go restoreLifecycle(ctx, storeReady, life, eventLog, units, log)
	go offboarder.Run(ctx, drainStepEvery, drainErrors(log))

	pollDone := make(chan struct{})
	go func() { poller.Run(ctx); close(pollDone) }()

	insightDone := make(chan struct{})
	go func() {
		r := insight.NewRunner(eventLog, insights)
		watchUnits(r, units, poller, life.Get, store.Open, log)
		r.Run(ctx)
		close(insightDone)
	}()

	recorder.JobOf = jobOf(store)
	recordDone := make(chan struct{})
	go func() { recorder.Run(ctx); close(recordDone) }()

	var memoryWorlds func(string) string
	if dsn == "" && os.Getenv("WORK_STORE") == "memory" {
		memoryWorlds = func(unit string) string {
			w, _ := unitWorld(units, life)(unit)
			return w
		}
		positions.SetMemoryWorlds(memoryWorlds)
	}

	storeDone := make(chan struct{})
	go func() {
		openStore(ctx, memoryWorlds, release, store, &world, &sched, eventLog, poller, held, draining(life), places, dsn, os.Getenv("WORK_STORE") == "memory", log, fleet.PruneFinished, func(pool *pgxpool.Pool) {
			worldcol.For(pool).Configure(func(unit string) string { return worldsOf(units)[unit] },
				func() { log.Info("world_columns_present", nil) })
			go alerts.Persist(ctx, alertEngine, alerts.NewPostgres(pool), log)
			positions.SetPrimary(replay.NewPostgres(pool))
			auditPool.Store(pool)
			go prunePositions(ctx, positions, log, fleet.PruneFinished)
		})
		close(storeDone)
	}()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Error("serve_failed", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}
	errc := make(chan error, 1)
	go func() { errc <- serve(srv, ln) }()
	log.Info("listening", logging.Fields{"version": version, "addr": addr, "units": len(units.Units())})

	select {
	case err := <-errc:
		log.Error("serve_failed", logging.Fields{"error": err.Error()})
		os.Exit(1)
	case <-ctx.Done():
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil && !errors.Is(err, context.Canceled) {
		log.Warn("shutdown_incomplete", logging.Fields{"error": err.Error()})
	}
	<-pollDone
	<-recordDone
	<-insightDone
	<-storeDone
}

// recordGathering turns each unit's inventory growth under a gathering task
// into the per-class counter and the yield heat layer. The heat credit lands
// on the cell the unit stood in at the poll, and only in the overworld, as
// every heat layer is.
func recordGathering(now time.Time, ids []string, tracker *gather.Tracker, fleet *metrics.Fleet, heatmap *heat.Store,
	snap []telemetry.Status, positions []telemetry.Position, live func(string) (telemetry.Live, bool)) {
	template := make(map[string]string, len(snap))
	for _, st := range snap {
		if st.Task != nil {
			template[st.ID] = st.Task.Template
		}
	}
	at := make(map[string]telemetry.Position, len(positions))
	for _, p := range positions {
		at[p.ID] = p
	}
	for _, id := range ids {
		lv, _ := live(id)
		g := tracker.Observe(id, lv.Online && !lv.Dead, template[id], lv.Inventory)
		if g.Total() == 0 {
			continue
		}
		fleet.Gathered(id, g.ByClass)
		if p := at[id]; p.Known && dimension.Name(p.Dim) == dimension.Overworld {
			heatmap.AddYield(id, now, float64(p.X), float64(p.Z), g.Total())
		}
	}
}

// tickLifecycle hands the lifecycle what this tick's poll read of each unit.
func tickLifecycle(now time.Time, life *lifecycle.Tracker, units *registry.Registry, poller *telemetry.Poller) {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	snap := units.Snapshot()
	var declared []lifecycle.Unit
	for _, u := range snap.Roster.Units() {
		declared = append(declared, lifecycle.Unit{ID: u.ID, Name: u.Name, World: u.World, Role: u.Role, Squad: u.Squad, Stopped: u.Stopped})
	}
	working := map[string]bool{}
	for _, s := range poller.Snapshot() {
		working[s.ID] = s.Task != nil
	}
	readings := make(map[string]lifecycle.Reading, len(declared))
	for _, u := range declared {
		if lv, ok := poller.Live(u.ID); ok && lv.Online {
			readings[u.ID] = lifecycle.Reading{Reached: true, InWorld: lv.Spawned, Working: working[u.ID],
				SessionID: events.CleanSession(lv.SessionID)}
		}
	}
	life.Tick(now, declared, snap.Complete, readings)
}

// restoreLifecycle starts the lifecycle once its history can be read. It
// waits out a database that is away, since starting without the history would
// record every unit as new.
func restoreLifecycle(ctx context.Context, ready <-chan struct{}, life *lifecycle.Tracker, history *events.Lazy, units *registry.Registry, log *logging.Logger) {
	var warned time.Time
	waiting := func(why string) {
		if ctx.Err() == nil && time.Since(warned) >= lifecycleWarnEvery {
			warned = time.Now()
			log.Warn("lifecycle_waiting", logging.Fields{"error": why,
				"effect": "no unit is retired and no removed unit's work is failed until the history is read"})
		}
	}
	for connected := false; !connected; {
		select {
		case <-ctx.Done():
			return
		case <-ready:
			connected = true
		case <-time.After(lifecycleWarnEvery):
			waiting("the store is not connected")
		}
	}
	for {
		var ids []string
		for _, u := range units.Units() {
			ids = append(ids, u.ID)
		}
		latest, err := latestChanges(ctx, history.QueryPrimary, ids, log)
		if err == nil {
			startLifecycle(life, units, latest, time.Now())
			log.Info("lifecycle_started", logging.Fields{"restored": len(latest)})
			return
		}
		waiting(err.Error())
		select {
		case <-ctx.Done():
			return
		case <-time.After(lifecycleRetry):
		}
	}
}

// declarationOf is what a unit's hello is checked against.
func declarationOf(snap *registry.Snapshot, id string) (lifecycle.Declaration, bool) {
	u, ok := snap.Roster.Get(id)
	if !ok {
		return lifecycle.Declaration{}, false
	}
	w, _ := snap.World(u.World)
	return lifecycle.Declaration{
		Unit:   lifecycle.Unit{ID: u.ID, Name: u.Name, World: u.World, Role: u.Role, Squad: u.Squad},
		KitRev: w.KitRev, Rev: snap.Rev,
	}, true
}

func onlineUnits(p *telemetry.Poller) map[string]bool {
	out := map[string]bool{}
	for _, s := range p.Snapshot() {
		out[s.ID] = s.Online
	}
	return out
}

// watchUnits tells the rules what the roster and the poller know of each unit.
func watchUnits(r *insight.Runner, units roster.View, p *telemetry.Poller,
	record func(string) (lifecycle.Record, bool), open func(context.Context, string) ([]work.Item, error),
	log *logging.Logger) {
	open = warnUnread(open, log)
	r.Activity = func(ctx context.Context) map[string]insight.UnitNow {
		snap, progress := p.SnapshotWithProgress()
		out := unitActivity(ctx, snap, progress, record, open)
		addPlans(out, p.Live)
		return out
	}
	r.Worlds = func() map[string]string { return worldsOf(units) }
	r.Online = func() map[string]bool { return onlineUnits(p) }
	r.Stopped = func() map[string]bool { return stoppedUnits(units) }
	r.InWorld = func() map[string]string { return unitsInWorld(p) }
}

// unitsInWorld maps each unit that says it has spawned to its connection.
func unitsInWorld(p *telemetry.Poller) map[string]string {
	out := map[string]string{}
	for _, s := range p.Snapshot() {
		if l, ok := p.Live(s.ID); ok && l.Spawned {
			out[s.ID] = l.SessionID
		}
	}
	return out
}

func stoppedUnits(r roster.View) map[string]bool {
	out := map[string]bool{}
	for _, u := range r.Units() {
		out[u.ID] = u.Stopped
	}
	return out
}

// worldsOf maps each rostered unit to its world, for the rules that compare
// worlds.
func worldsOf(r roster.View) map[string]string {
	out := map[string]string{}
	for _, u := range r.Units() {
		out[u.ID] = u.World
	}
	return out
}

// mountMetrics serves /metrics on the listener the cluster scrapes. It is
// registered like any other route and so is reachable by anything that can
// reach the pod; keeping it off the public host is the HTTPRoute's job, which
// lists paths and does not list this one.
func mountMetrics(f *metrics.Fleet) func(*http.ServeMux) {
	return func(mux *http.ServeMux) { mux.Handle("GET /metrics", f.Handler()) }
}

// squadGate adapts the console's auth to the squad routes' gate, which asks
// only for the signed-in operator's id: the shared squad package cannot
// name crew-control's auth types.
type squadGate struct{ a *auth.Auth }

func (g squadGate) Require(h http.Handler) http.Handler { return g.a.Require(h) }

func (g squadGate) Operator(r *http.Request) (string, bool) {
	op, ok := g.a.Operator(r)
	return op.ID, ok
}

// saveSource reads the world save behind the unit detail route. Unset, the
// route still answers with what the live poll holds and says the save is
// off; a wrong view directory or interval is a config error, like anywhere
// else.
func saveSource(log *logging.Logger) (detail.Source, error) {
	dir := os.Getenv("CREW_WORLD_DB")
	if dir == "" {
		return nil, nil
	}
	every := detail.DefaultEvery
	if v := os.Getenv("CREW_WORLD_EVERY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return nil, fmt.Errorf("CREW_WORLD_EVERY %q is not a duration of a second or more", v)
		}
		every = d
	}
	work := os.Getenv("CREW_WORLD_WORK")
	if work == "" {
		work = defaultWorldView
	}
	return &detail.Save{WorldDir: dir, WorkDir: work, Every: every, Timeout: worldReadTimeout, Log: log}, nil
}

// dataDir is the persistent volume, shared by everything kept in files.
func dataDir() string {
	if d := os.Getenv("DATA_DIR"); d != "" {
		return d
	}
	return "/data"
}

// postgresDSN is empty when PG_HOST is unset. The password is read apart from
// the host so it can come from a Secret; url.UserPassword escapes it.
func postgresDSN() (string, error) {
	host := os.Getenv("PG_HOST")
	if host == "" {
		return "", nil
	}
	port := 5432
	if v := os.Getenv("PG_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("PG_PORT %q is not a port", v)
		}
		port = n
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(os.Getenv("PG_USERNAME"), os.Getenv("PG_PASSWORD")),
		Host:     net.JoinHostPort(host, strconv.Itoa(port)),
		Path:     "/" + os.Getenv("PG_DATABASE"),
		RawQuery: "sslmode=require",
	}
	return u.String(), nil
}

// openStore fills store once a backend is ready, then prunes it until ctx
// ends. A database that is down at start must not stop the console, so the
// work routes answer 503 while this retries.
//
// The memory store needs an explicit opt-in: a production deployment that
// lost its PG_HOST would otherwise run on a queue that vanishes on restart,
// and nothing would say so. Unconfigured behaves like a database that is down.
func openStore(ctx context.Context, memoryWorlds func(string) string, release *releaser, store *work.Lazy, world *atomic.Pointer[ledger.Ledger], sched *atomic.Pointer[jobs.Scheduler], eventLog *events.Lazy, poller *telemetry.Poller, held, leaving func(string) bool, places []ledger.Place, dsn string, memory bool, log *logging.Logger, observe prune.Observer, onPool ...func(*pgxpool.Pool)) {
	var (
		backend work.Store
		led     ledger.Ledger
		js      jobs.Store
	)
	switch {
	case dsn == "" && memory:
		log.Info("work_store_memory", nil)
		backend = work.NewMemory()
		memLedger, memEvents := ledger.NewMemory(), events.NewMemory()
		memLedger.WorldOf, memEvents.WorldOf = memoryWorlds, memoryWorlds
		led = memLedger
		js = jobs.NewMemory()
		eventLog.Connect(memEvents)
	case dsn == "":
		log.Error("work_store_unconfigured", logging.Fields{"effect": "work routes answer 503; set PG_HOST, or WORK_STORE=memory for development"})
		return
	default:
		wait := time.Second
		warned := false
		for backend == nil {
			pg, err := work.OpenPostgres(ctx, dsn, connectTimeout)
			if err == nil {
				defer pg.Close()
				log.Info("work_store_ready", nil)
				backend = pg
				led = ledger.NewPostgres(pg.Pool())
				js = jobs.NewPostgres(pg.Pool())
				eventLog.Connect(events.NewPostgres(pg.Pool()))
				for _, f := range onPool {
					f(pg.Pool())
				}
				break
			}
			if ctx.Err() != nil {
				return
			}
			if !warned {
				warned = true
				log.Error("work_store_unavailable", logging.Fields{"error": err.Error()})
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(wait*2, maxRetryWait)
		}
	}
	if places != nil {
		seedCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		err := led.Seed(seedCtx, places)
		cancel()
		if err != nil {
			log.Error("places_seed_failed", logging.Fields{"error": err.Error()})
		} else {
			log.Info("places_seeded", logging.Fields{"count": len(places)})
		}
	}
	var declared func(string) bool
	if release != nil {
		declared = release.declared
		// Before any unit can poll, so that none is handed work left by a
		// unit that was removed or moved while the store was away.
		release.Pass(ctx, backend)
	}
	world.Store(&led)
	store.Set(backend)

	units := func(ctx context.Context) ([]ledger.UnitStatus, error) {
		return unitStatuses(ctx, withoutHeld(poller.Snapshot(), busyFor(held, leaving)), backend)
	}
	checks := jobs.DefaultChecks()
	checks[jobs.KindStock] = jobs.StockCheck(led, units, time.Now)
	checks[jobs.KindCraft] = jobs.CraftCheck(led, units)
	scheduler := jobs.New(jobs.Config{
		Jobs: js, Work: backend, Checks: checks, Log: log, Units: units,
		Declared:   declared,
		Leaving:    leaving,
		Notify:     func(uuid.UUID) { poller.PublishJobs() },
		NotifyWork: poller.PublishWork,
	})
	sched.Store(scheduler)
	// Streams that opened before the store was ready have no job list yet.
	poller.PublishJobs()
	schedDone := make(chan struct{})
	go func() { scheduler.Run(ctx); close(schedDone) }()
	defer func() { <-schedDone }()

	for {
		failed := false
		n, err := backend.Prune(ctx, time.Now().Add(-pruneAfter))
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failed = true
			log.Warn("work_prune_failed", logging.Fields{"error": err.Error()})
		} else {
			log.Info("work_pruned", logging.Fields{"rows": n})
		}
		observe.Report(metrics.PruneWork, n, err)
		// History keeps at least a month; the same loop and cadence as the
		// queue, so one pass a day prunes the whole append-only side of the
		// database.
		rep, err := eventLog.Prune(ctx, time.Now().Add(-events.MinRetention), 0, false)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failed = true
			log.Warn("event_prune_failed", logging.Fields{"error": err.Error(), "rows": rep.Pruned})
		} else if rep.Pruned > 0 {
			log.Info("event_pruned", logging.Fields{"rows": rep.Pruned})
		}
		observe.Report(metrics.PruneEvent, rep.Pruned, err)
		wait := pruneEvery
		if failed {
			wait = pruneRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// chainWake makes a finished job item wake the scheduler after the hook that
// was already there. The scheduler is a hint only; it re-reads the store.
func chainWake(prev func(work.Item), sched *atomic.Pointer[jobs.Scheduler]) func(work.Item) {
	return func(it work.Item) {
		if prev != nil {
			prev(it)
		}
		if s := sched.Load(); s != nil {
			s.Wake()
		}
	}
}

// exportAudit records each event-window export: the operator, the window id and
// bounds, and nothing of the window's content. The log line is written first and
// always; the row follows when the database and its table are there.
func exportAudit(log *logging.Logger, pool *atomic.Pointer[pgxpool.Pool]) func(export.Audit) {
	return func(a export.Audit) {
		log.Info("event_window_exported", logging.Fields{"operator": a.Operator, "window_id": a.WindowID,
			"unit": a.Unit, "job": a.Job, "from": a.From.Format(time.RFC3339), "to": a.To.Format(time.RFC3339), "lines": a.Lines})
		p := pool.Load()
		if p == nil {
			log.Warn("export_audit_not_stored", logging.Fields{"window_id": a.WindowID, "error": "no database"})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		if err := export.Record(ctx, p, a); err != nil {
			log.Warn("export_audit_not_stored", logging.Fields{"window_id": a.WindowID, "error": err.Error()})
		}
	}
}

// jobOf reads the job a task was queued by, zero for an operator's own task or
// one the queue no longer holds.
func jobOf(store work.Store) func(context.Context, uuid.UUID) (uuid.UUID, error) {
	return func(ctx context.Context, task uuid.UUID) (uuid.UUID, error) {
		it, err := store.Get(ctx, task)
		if errors.Is(err, work.ErrNotFound) {
			return uuid.Nil, nil
		}
		if err != nil || it.JobID == nil {
			return uuid.Nil, err
		}
		return *it.JobID, nil
	}
}

// unitEventSink records an event a unit reported about itself. FromUnit does
// the validation: a kind outside the closed list or a malformed session is
// refused, an unknown reason code is stored as other.
func unitEventSink(rec *events.Writer, now func() time.Time) func(string, []byte) error {
	return func(unit string, body []byte) error {
		var u events.UnitEvent
		dec := json.NewDecoder(bytes.NewReader(body))
		if err := dec.Decode(&u); err != nil {
			return err
		}
		e, err := events.FromUnit(unit, u, now())
		if err != nil {
			return err
		}
		rec.Add(e, events.Hint{})
		return nil
	}
}

// bornEvent maps a polled event onto its history row, and the hint the idle
// rule reads. The feed's text rides in the payload, with the template and
// duration where known; a task id the queue would not recognise stays in it
// too: history keeps what it was told, not only what it can join.
func bornEvent(b telemetry.Born) (events.Event, events.Hint) {
	payload := map[string]any{"text": b.Text}
	if b.Template != "" {
		payload["template"] = b.Template
	}
	if b.Took > 0 {
		payload["duration_ms"] = b.Took.Milliseconds()
	}
	if b.DayPhase != "" {
		payload["day_phase"] = b.DayPhase
	}
	for k, v := range b.Attrs {
		payload[k] = v
	}
	// Two names from closed lists: the stored form of where the unit was. They
	// are payload keys, not columns, so history from before them reads empty.
	if b.World != "" {
		payload["world"] = b.World
	}
	if b.Dim != "" {
		payload["dim"] = b.Dim
	}
	e := events.Event{Unit: b.Unit, At: b.At, Kind: b.Kind, Severity: b.Level,
		SessionID: events.CleanSession(b.Session), CrewVersion: events.CleanVersion(b.Version)}
	if id, err := uuid.Parse(b.Task); err == nil {
		e.TaskID = &id
	} else if b.Task != "" {
		payload["task"] = b.Task
	}
	e.Payload, _ = json.Marshal(payload)
	if b.Pos.Known {
		e.Pos = &events.Pos{X: float64(b.Pos.X), Y: float64(b.Pos.Y), Z: float64(b.Pos.Z)}
	}
	h := events.Hint{Task: b.Task, Template: b.Template, Took: b.Took, ReasonCode: b.ReasonCode}
	events.Enrich(&e, h)
	return e, h
}

// unitStatuses joins telemetry with each unit's unfinished work, in roster order.
func unitStatuses(ctx context.Context, snap []telemetry.Status, store work.Store) ([]ledger.UnitStatus, error) {
	open := make(map[string][]work.Item, len(snap))
	for _, s := range snap {
		items, err := store.Open(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		open[s.ID] = items
	}
	return ledger.Statuses(snap, open), nil
}

// withoutHeld reads a held unit as offline, so that no job step is given to it
// and one already queued on it moves to another unit.
func withoutHeld(snap []telemetry.Status, held func(string) bool) []telemetry.Status {
	if held == nil {
		return snap
	}
	out := slices.Clone(snap)
	for i := range out {
		if held(out[i].ID) {
			out[i].Online = false
		}
	}
	return out
}

// observeSeen records what a unit saw. It runs on the report request, so it
// is bounded; a lost observation costs a stale stock row until the next look.
// The log names the place and unit only, never where it is or what it holds.
func observeSeen(world *atomic.Pointer[ledger.Ledger], log *logging.Logger) func(string, work.Seen) {
	return func(unit string, s work.Seen) {
		l := world.Load()
		if l == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		pos := ledger.Pos{X: s.Chest.X, Y: s.Chest.Y, Z: s.Chest.Z}
		if err := (*l).Observe(ctx, unit, s.At, pos, s.Items, s.Partial); err != nil {
			log.Warn("stock_observe_failed", logging.Fields{"unit": unit, "error": err.Error()})
			return
		}
		// Only a configured place's id is logged: an unnamed chest's id spells
		// out its coordinates, and an operator-named one is not ours to vouch for.
		place := "unnamed"
		if p, ok, err := (*l).ChestAt(ctx, pos); err == nil && ok && p.Seeded {
			place = p.ID
		}
		log.Info("stock_observed", logging.Fields{"place": place, "unit": unit})
	}
}

// who reports whether a request carries a valid operator session; it decides
// once per stream whether work events are sent.
func newHandler(units roster.View, poller *telemetry.Poller, saves detail.Source, who func(*http.Request) (auth.Operator, bool), log *logging.Logger, mounts ...func(*http.ServeMux)) http.Handler {
	mux := http.NewServeMux()
	for _, m := range mounts {
		m(mux)
	}
	mux.HandleFunc("GET /v1/units/stream", poller.StreamHandler(func(r *http.Request) bool {
		_, ok := who(r)
		return ok
	}))
	console.Mount(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	// The proxy bypasses the mux, which would answer an unclean path with a
	// redirect before the proxy could refuse it.
	unitProxy := proxy.Handler(units, log)
	// The detail route is crew-control's own, not a unit's, so it is served
	// here rather than added to the proxy's allow-list, which is public.
	unitDetail := detail.Handler(units, poller.Live, saves, gateFunc(who))
	routes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/units/") {
			// Only this exact spelling is crew-control's; anything else
			// under /units/ goes to the proxy, which answers what is not
			// on its allow-list with 404. No mux is involved, so the
			// unit's id is taken out of the path here.
			if strings.HasSuffix(r.URL.Path, "/detail") {
				r.SetPathValue("id", strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/units/"), "/detail"))
				unitDetail.ServeHTTP(w, r)
				return
			}
			unitProxy.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	// Around everything, so that a route added anywhere has the limit.
	return auth.BoundBodies(routes, bodyTimeout, log, unitCall(mux))
}

// gateFunc adapts the operator check to the detail route's gate.
type gateFunc func(*http.Request) (auth.Operator, bool)

func (f gateFunc) Operator(r *http.Request) (auth.Operator, bool) { return f(r) }

// prunePositions holds replay history to the event history's retention, on the
// same daily cadence as the other prunes.
func prunePositions(ctx context.Context, s replay.Store, log *logging.Logger, observe prune.Observer) {
	for {
		wait := pruneEvery
		n, err := s.Prune(ctx, time.Now().Add(-events.MinRetention))
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait = pruneRetry
			log.Warn("position_prune_failed", logging.Fields{"error": err.Error(), "rows": n})
		} else if n > 0 {
			log.Info("position_pruned", logging.Fields{"rows": n})
		}
		observe.Report(metrics.PrunePosition, n, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// heatEvery reads HEAT_SAMPLE; a bad or too-short value falls back to the
// default rather than stopping the service over a tuning knob.
func heatEvery(log *logging.Logger) time.Duration {
	v := os.Getenv("HEAT_SAMPLE")
	if v == "" {
		return heat.DefaultEvery
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < heat.MinEvery {
		log.Warn("heat_sample_ignored", logging.Fields{"value": v})
		return heat.DefaultEvery
	}
	return d
}

// unitRole reads a unit's role from the last status poll; empty when the
// unit is unknown or reported none.
func unitRole(p *telemetry.Poller) func(string) string {
	return func(id string) string {
		for _, s := range p.Snapshot() {
			if s.ID == id {
				return s.Role
			}
		}
		return ""
	}
}
