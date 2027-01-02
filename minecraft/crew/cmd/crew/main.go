// Command crew is a programmable worker unit on a Bedrock server. In this
// first form it only joins, keeps track of itself and reports what it
// believes; skills arrive with crew-control.
//
// It has no chat and no model client, by design: crew's behaviour is the code
// it ships (docs/specs/2026-10-14-crew-design.md).
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/librarylog"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/liveness"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/mcdial"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/mcproto"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/presence"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/skin"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/afk"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/camera"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/control"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/dnsevict"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/memory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessiondiag"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/statusapi"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape/blocktable"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	connectTimeout = 30 * time.Second
	// A NetherNet server is not reached until signaling, ICE and the DTLS and
	// SCTP handshakes have all finished, which takes several round trips where
	// RakNet takes one.
	netherNetConnectTimeout = 45 * time.Second
	// An idle unit takes afkbot's budget, which FWB's NetherNet was measured
	// against with the Xbox and PlayFab sign-in counted in.
	idleNetherNetConnectTimeout = 60 * time.Second
	// Far longer than connectTimeout: a freshly started server loads its
	// world for the first player in, and abandoning a login the server would
	// have completed is worse than waiting.
	spawnTimeout = 90 * time.Second

	// Bounds the wait for the server to be told the unit left. Without it the
	// process exits first, the server keeps the old player until its own
	// timeout, and the next login comes up as "crew-1(2)". Well inside the
	// pod's termination grace period.
	leaveTimeout = 5 * time.Second

	// The overworld's -64..319 in 16-block sections.
	sectionsPerColumn = 24

	// Bounds one poll of the server agent, so a hung agent delays the next
	// answer rather than stopping the poller.
	presenceTimeout = 5 * time.Second
)

func connectBudget(cfg config.Config) time.Duration {
	if cfg.NetherNet() {
		if cfg.Idle() {
			return idleNetherNetConnectTimeout
		}
		return netherNetConnectTimeout
	}
	return connectTimeout
}

// storedSubChunks sizes the world store to the whole view, one chunk of margin
// all round. The server never resends a chunk the client already had, so a
// smaller store loses blocks for good. A solid section is about 16 KiB and an
// all-air one costs nothing, so a view of 8 is at most about 100 MiB.
func storedSubChunks(viewDistance uint8) int {
	r := float64(viewDistance) + 1
	return int(math.Ceil(math.Pi*r*r)) * sectionsPerColumn
}

var version = "dev"

const (
	dnsEvictAfter = 5 * time.Minute
	dnsEvictEvery = 30 * time.Second
)

func main() {
	log := logging.New(os.Getenv("LOG_LEVEL"))
	unitevent.SetVersion(version)

	cfg, err := config.Load()
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}

	log = log.With(logging.Fields{"unit": cfg.UnitID})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := run(ctx, stop, cfg, openTokenSource, log)
	stop()
	os.Exit(code)
}

// run is the unit's whole life and returns the process exit code. stop ends
// ctx, for a failure no caller of run could otherwise signal.
func run(ctx context.Context, stop context.CancelFunc, cfg config.Config, open tokenOpener, log *logging.Logger) int {
	if cfg.Offline {
		log.Warn("auth_offline", logging.Fields{"note": "no sign-in; only a server with online mode off accepts this unit"})
	}
	// The server collides with every block's real shape, not only the families
	// shape models by hand.
	shape.Fallback = blocktable.Boxes
	tracker := belief.New(time.Now)
	dec := newDecoder(log)
	hub, beginSession := newCamera(cfg, tracker, dec, log)
	world := blocks.New(dec, storedSubChunks(cfg.ViewDistance))
	remembered := openMemory(cfg.MemoryFile, log)
	lifeCfg := lifeConfig(cfg, world)
	if remembered != nil {
		lifeCfg.Memory = remembered
	}
	lf := life.New(lifeCfg, world, tracker.Snapshot, logAdapter{log}, rand.New(rand.NewSource(time.Now().UnixNano())))
	idle := newIdleReflex(cfg, tracker, lf, logAdapter{log})
	guard := skill.Guard{Each: lf.EachEntity, Threat: life.Threat, Crew: arena.DefaultCrewNames}
	// A record that cannot be read leaves the unit without scaffolding rather
	// than forgetting what may still stand.
	journal, err := scaffold.Open(cfg.ScaffoldFile)
	if err != nil {
		log.Error("scaffold_record_unreadable", logging.Fields{"error": err.Error()})
	}
	skillOptions := unitSkillOptions(cfg, logAdapter{log}, guard, journal)
	runner := newUnitRunner(func(t task.Template) ([]skill.Skill, error) {
		return task.Expand(t, world, tracker.Snapshot, append(skillOptions(), skill.WithDrops(lf))...)
	}, tracker.Snapshot, time.Duration(cfg.TaskTimeoutS)*time.Second, logAdapter{log}, lf)
	runner.SetRole(string(cfg.Role))
	// An idle unit never breaks a block, whatever an earlier mode left on disk.
	if journal != nil && !cfg.Idle() {
		runner.SetCleanup(func() (skill.Skill, bool) {
			if s := tracker.Snapshot(); !journal.Due(s.Dimension, s.Position[0], s.Position[2]) {
				return nil, false
			}
			return skill.NewTeardown(world, tracker.Snapshot, journal, skill.WithLogger(logAdapter{log})), true
		}, func() {
			if err := journal.Failed(); err != nil {
				log.Error("scaffold_record_unwritable", logging.Fields{"error": err.Error()})
			}
		})
	}
	task.EnableHarness(cfg.Harness)
	// Only a unit that answers to crew-control can be drained. What it was
	// last told is read before anything can start work or join the world.
	var draining *drain.Switch
	if cfg.ControlURL != nil && !cfg.Idle() {
		draining = openDrain(cfg.DrainFile, lf, log)
	}
	// Before anything that waits on the network: the liveness probe hits this
	// server, and a unit whose sign-in or control-plane lookup is slow would
	// otherwise be restarted before it ever answered. /readyz stays 503 until
	// the unit is in the world, unless it is parked.
	tactView := tacticsView(cfg, lf)
	// The planner is made after the status server, which must not wait for it.
	var planner atomic.Pointer[task.Planner]
	options := planOptions(scaffoldOptions(statusOptions(lf, tactView, cfg.Harness, tracker), journal, tracker), cfg, &planner)
	options = append(options, statusapi.WithPhase(draining.Phase))
	srv := &http.Server{Addr: cfg.StatusAddr, Handler: statusHandler(tracker, version, unitInfo(cfg), hub, runner, cfg.TasksToken, options...), ReadHeaderTimeout: 5 * time.Second}
	var statusFailed atomic.Bool
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("status_api_failed", logging.Fields{"error": err.Error()})
			statusFailed.Store(true)
			stop()
		}
	}()
	// Bounded: Shutdown waits up to five seconds for a connection that never
	// sent a request, which would hold the whole process open on exit.
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	// A unit that cannot serve /healthz must not exit as if it had finished,
	// and the cancel that follows can make a later step fail with a misleading
	// error, so the status failure decides the exit code.
	exit := func(code int) int {
		if statusFailed.Load() {
			return 1
		}
		return code
	}

	if cfg.DNSEvictDir != "" {
		control := ""
		if cfg.ControlURL != nil {
			control = cfg.ControlURL.String()
		}
		go dnsevict.Watch{
			Dir:    cfg.DNSEvictDir,
			Record: cfg.DNSEvictRecord,
			Hosts:  dnsevict.Hosts(cfg.Host, control),
			After:  dnsEvictAfter,
			Every:  dnsEvictEvery,
			Log:    logAdapter{log},
		}.Run(ctx)
	}

	// SetSquad must precede the runner's first tick, and the client's
	// goroutines are the unit's own, so they end with the signal context.
	if sc := newSquadClient(cfg, tracker.Snapshot, logAdapter{log}); sc != nil {
		sc.SetQuiet(draining.Parked)
		go sc.Run(ctx)
		lf.SetSquad(sc)
		if ps := newProfileSync(cfg, sc, lf, logAdapter{log}); ps != nil {
			ps.state = tactView
			go ps.run(ctx, profilePoll)
		}
		if ds := newDuelSync(cfg, sc, lf, logAdapter{log}); ds != nil {
			go ds.run(ctx, duelPoll)
		}
	} else if cfg.Role.IsWarrior() {
		log.Warn("squad_off", logging.Fields{"note": "CREW_ROLE is set but CONTROL_URL is not; the warrior leads itself and hears no orders"})
	}
	runner.SetReflex(unitReflex(lf, idle))
	go runner.Run(ctx)
	plan, err := task.ParsePlan(cfg.WorkPlan)
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": "WORK_PLAN: " + err.Error()})
		return exit(1)
	}
	var lc *control.Lifecycle
	var standing *task.Planner
	if plan != nil && !cfg.Idle() {
		standing = task.NewPlanner(runner, plan)
	}
	if cfg.ControlURL != nil && !cfg.Idle() {
		lc = control.NewLifecycle(identityOf(cfg))
		client := control.New(cfg.ControlURL, cfg.UnitID, cfg.ControlToken, runner, logAdapter{log})
		client.Report(lc, lf)
		lc.Drain(draining)
		client.Drain(draining)
		if standing != nil {
			standing.Gate = lc.PlanAllowed
		}
		go client.Run(ctx)
	}
	if standing != nil {
		runPlanner(ctx, &planner, standing)
	}
	auth, err := resolveAuth(ctx, cfg, open)
	if err != nil {
		log.Error("auth_failed", logging.Fields{"error": err.Error()})
		return exit(1)
	}

	if cfg.JoinDelayS > 0 {
		select {
		case <-time.After(time.Duration(cfg.JoinDelayS) * time.Second):
		case <-ctx.Done():
			return exit(0)
		}
	}

	// One for the whole process, so that reports stay in order across sessions.
	var chests chestgate.Gate
	if cfg.SharedChests && !cfg.Idle() {
		client := chestgate.New(cfg.ControlURL, cfg.UnitID, cfg.ControlToken, cfg.Protect, logAdapter{log})
		// So that what was lowered or dropped since the last run is given up
		// without waiting for a chest to be visited.
		client.Until(ctx)
		go client.Declare(ctx)
		chests = client
	}

	gate, runPresence := presenceGate(cfg, logAdapter{log})
	// Presence is for idle units alone, which are never drained, so the two
	// gates never stand in each other's way.
	if draining != nil {
		gate = draining
	}
	if runPresence != nil {
		go runPresence(ctx)
	}
	runConnectLoop(ctx,
		loopOptions{
			minDelay: time.Duration(cfg.ReconnectMinMs) * time.Millisecond,
			maxDelay: time.Duration(cfg.ReconnectMaxMs) * time.Millisecond,
			after:    time.After,
		},
		gate,
		func(ctx context.Context, spawned func()) error {
			return session(ctx, cfg, auth, tracker, world, hub, runner, journal, remembered, lf, idle, draining, beginSession, spawned, lc, chests, log)
		},
		tracker.Reset,
		logAdapter{log},
	)
	return exit(0)
}

// openDrain reads what the unit was last told about draining and has its life
// leave its kit and food alone while it is.
func openDrain(file string, lf *life.Life, log *logging.Logger) *drain.Switch {
	s := drain.Open(file, func(err error) {
		log.Error("drain_record_failed", logging.Fields{"error": err.Error()})
	})
	lf.Leaving(s.Draining)
	return s
}

// presenceGate returns what the connect loop waits on, and the poller to run
// beside it when PRESENCE_URL is set. Config allows that only in idle mode,
// so a worker always gets the gate that admits at once.
func presenceGate(cfg config.Config, log presence.Logger) (presence.Gate, func(context.Context)) {
	p := cfg.Presence
	if !p.Enabled() {
		return presence.AlwaysPresent{}, nil
	}
	client := presence.NewClient(p.URL, p.ActorID, p.Token, &http.Client{Timeout: presenceTimeout})
	r := presence.NewReconciler(client, p.Default, time.Duration(p.PollMs)*time.Millisecond, version, log)
	log.Info("presence_enabled", map[string]any{
		"actor_id": p.ActorID,
		"url":      redactedURL(p.URL),
		"default":  string(p.Default),
		"poll_ms":  p.PollMs,
	})
	return r, r.Run
}

// redactedURL hides a URL's userinfo password before it reaches the log.
func redactedURL(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Redacted()
	}
	return raw
}

// logAdapter exists because Go method sets do not unify the named
// logging.Fields with the plain map the loop's interface is written against.
type logAdapter struct{ l *logging.Logger }

func (a logAdapter) Info(e string, f map[string]any)  { a.l.Info(e, logging.Fields(f)) }
func (a logAdapter) Warn(e string, f map[string]any)  { a.l.Warn(e, logging.Fields(f)) }
func (a logAdapter) Error(e string, f map[string]any) { a.l.Error(e, logging.Fields(f)) }

// declinePack refuses every pack the server offers. Unit login then skips the
// chunked download and goes straight to the world; the server still lets the
// unit in when it marks packs required.
func declinePack(uuid.UUID, string, int, int) bool { return false }

// spawnedFields is the spawn log line. It is a function of its own so a test
// can hold it to the rule that positions never reach a log.
func spawnedFields(xuid string, viewDistance uint8) logging.Fields {
	return logging.Fields{"xuid": xuid, "view_distance": viewDistance}
}

// dialServer connects the unit to the server at addr and returns once the
// transport and login are up; the caller still waits for the spawn. The
// transport follows addr: an http(s):// URL is NetherNet, anything else RakNet.
func dialServer(ctx context.Context, cfg config.Config, auth authn, unitSkin skin.Skin, addr string, libraryLog *slog.Logger, log *logging.Logger) (*minecraft.Conn, func(time.Duration), error) {
	// The server upgrades itself on restart; announcing the server's own
	// protocol number keeps a release that changed no packets from kicking
	// crew before login.
	proto := mcproto.Negotiate(ctx, addr, func(ad mcproto.Advertisement) {
		log.Warn("protocol_spoofed", logging.Fields{
			"compiled_protocol":   minecraft.DefaultProtocol.ID(),
			"advertised_protocol": ad.Protocol,
			"server_version":      ad.Version,
		})
	})

	conn, leave, err := mcdial.DialWithLeave(ctx, minecraft.Dialer{
		TokenSource:  auth.tokens,
		IdentityData: auth.identity,
		Protocol:     proto,
		// Unset, the library discards why it closed a connection and the read
		// that follows only says the connection is closed.
		ErrorLog: libraryLog,
		// NetherNet has no port redirect. The library would still read the
		// port from a RakNet-style pong it synthesises for the server, and a
		// server name containing ";" shifts that field and turns the signaling
		// port into 0. RakNet keeps following the pong, as before.
		DisablePortFollowing: cfg.NetherNet(),
		// A headless unit never renders, so a world resource pack is dead
		// weight that the login would otherwise wait on.
		DownloadResourcePack: declinePack,
		ClientData:           skinClientData(unitSkin),
	}, addr, connectBudget(cfg), spawnTimeout)
	if err != nil {
		return nil, nil, fmt.Errorf("dial: %w", err)
	}
	return conn, leave, nil
}

// runPlanner starts the standing plan and lets the status API read it.
func runPlanner(ctx context.Context, holder *atomic.Pointer[task.Planner], p *task.Planner) {
	holder.Store(p)
	go p.Run(ctx)
}

// planOptions reports the standing plan of a unit that is configured with one.
func planOptions(opts []statusapi.Option, cfg config.Config, planner *atomic.Pointer[task.Planner]) []statusapi.Option {
	if cfg.WorkPlan == "" || cfg.Idle() {
		return opts
	}
	return append(opts, statusapi.WithPlan(func() bool {
		p := planner.Load()
		return p != nil && p.Due()
	}))
}

// scaffoldOptions adds what the unit still has standing to its state.
func scaffoldOptions(opts []statusapi.Option, journal *scaffold.Journal, tracker *belief.Tracker) []statusapi.Option {
	if journal == nil {
		return opts
	}
	return append(opts, statusapi.WithScaffold(func() statusapi.Scaffold {
		dim := tracker.Snapshot().Dimension
		return statusapi.Scaffold{Standing: len(journal.All(dim)), GaveUp: journal.GaveUp(dim)}
	}))
}

func session(ctx context.Context, cfg config.Config, auth authn, tracker *belief.Tracker, world *blocks.Store, hub *camera.Hub, runner *task.Runner, journal *scaffold.Journal, remembered *memory.Store, lf *life.Life, idle *afk.Reflex, draining *drain.Switch, beginSession func(ctx context.Context, addr string), spawned func(), lc *control.Lifecycle, chests chestgate.Gate, log *logging.Logger) error {
	unitSkin := unitSkinFor(cfg, log)
	addr := cfg.Address()

	lib := librarylog.New(libraryLogSink(log), time.Now)
	defer lib.Close()
	conn, leave, err := dialServer(ctx, cfg, auth, unitSkin, addr, lib.Logger(), log)
	if err != nil {
		return err
	}
	defer leave(leaveTimeout)

	// ReadPacket does not watch ctx, so shutdown would otherwise wait for the
	// server's next packet.
	stopClose := context.AfterFunc(ctx, func() { leave(leaveTimeout) })
	defer stopClose()

	if err := conn.DoSpawnContext(ctx); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	gd := conn.GameData()
	tracker.Spawn(gd.EntityRuntimeID, gd.PlayerPosition, gd.Yaw, gd.Pitch, gd.Dimension)
	tracker.SetUniqueID(gd.EntityUniqueID)
	seedClock(tracker.SetClock, gd.GameRules, gd.DayCycleLockTime)
	tracker.ItemNames(gd.Items)
	world.SetDimension(gd.Dimension)
	if journal != nil {
		// The server and the level's name tell one world from another; the
		// seed would too, and must never be written anywhere.
		journal.SetWorld(addr + "/" + gd.WorldName)
	}
	if remembered != nil {
		remembered.SetWorld(addr + "/" + gd.WorldName)
	}
	defer world.Reset()
	stats := sessiondiag.NewStats(time.Now)
	u := newUnit(gd.EntityRuntimeID, tracker, world, hub, runner, lf, stats.Count(conn))
	markCtx, stopMark := context.WithCancel(ctx)
	defer stopMark()
	go markDraining(markCtx, conn.WritePacket, gd.EntityRuntimeID, draining.Draining, markEvery)
	u.correctionLog = logAdapter{log}
	u.items = gd.Items
	u.chests = chests
	if idle != nil {
		idle.Begin(gd.EntityRuntimeID, gd.EntityUniqueID)
		u.afk = idle
	}
	defer u.end()
	beginSession(ctx, addr)
	if hub != nil {
		hub.Spawn(gd.EntityRuntimeID)
		hub.SetItems(gd.Items)
		seedClock(hub.SetClock, gd.GameRules, gd.DayCycleLockTime)
		// The server never sends a unit its own skin back, and the camera
		// draws the unit's body in the third-person modes.
		if px, err := base64.StdEncoding.DecodeString(unitSkin.Data); err == nil {
			hub.SetOwnSkin(unitSkin.Width, unitSkin.Height, px, false)
		}
		defer hub.Reset()
	}
	log.Info("spawned", spawnedFields(conn.IdentityData().XUID, cfg.ViewDistance))
	spawned()
	if lc != nil {
		lc.Spawned(factsOf(cfg, serverVersion(ctx, addr), conn.Proto().ID(), gd.EntityUniqueID))
		defer lc.Left()
	}

	if err := conn.WritePacket(&packet.RequestChunkRadius{ChunkRadius: int32(cfg.ViewDistance), MaxChunkRadius: cfg.ViewDistance}); err != nil {
		return fmt.Errorf("request chunk radius: %w", err)
	}

	respawner := liveness.New(gd.EntityRuntimeID)
	// Armed only now: the login and spawn have their own time limits.
	var packets atomic.Uint64
	var silent atomic.Bool
	var lastRead atomic.Int64
	lastRead.Store(time.Now().UnixNano())
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go watchSilence(watchCtx, silenceLimit, &packets, func() {
		silent.Store(true)
		metricSilentSessions.Inc()
		quiet := time.Since(time.Unix(0, lastRead.Load()))
		log.Warn("server_silent", logging.Fields{"session_id": sessionid.Current(), "quiet_s": int(quiet.Seconds())})
		leave(leaveTimeout)
	})
	for {
		pk, err := conn.ReadPacket()
		if silent.Load() {
			logSessionClosed(log, stats, lib, conn.Context(), errServerSilent)
			return fmt.Errorf("read: %w", errServerSilent)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logSessionClosed(log, stats, lib, conn.Context(), err)
			return fmt.Errorf("read: %w", err)
		}
		stats.PacketRead()
		packets.Add(1)
		lastRead.Store(time.Now().UnixNano())
		if err := u.apply(pk); err != nil {
			return fmt.Errorf("start acting: %w", err)
		}

		if sc, ok := pk.(*packet.ShowCredits); ok {
			if err := closeCredits(conn, gd.EntityRuntimeID, sc); err != nil {
				return fmt.Errorf("close credits: %w", err)
			}
			log.Info("credits_closed", logging.Fields{"session_id": sessionid.Current()})
		}

		if cd, ok := pk.(*packet.ChangeDimension); ok {
			if err := arrive(conn, gd.EntityRuntimeID, cd); err != nil {
				return fmt.Errorf("finish dimension change: %w", err)
			}
			log.Info("changed_dimension", logging.Fields{"session_id": sessionid.Current(), "dimension": cd.Dimension})
		}

		// A dead unit stays connected and spawned; only the respawn
		// handshake shows it, so belief is told explicitly.
		handled, err := respawner.Handle(pk, conn)
		if err != nil {
			log.Error("respawn_failed", logging.Fields{"error": err.Error()})
			continue
		}
		if !handled {
			continue
		}
		if respawner.Dead() {
			tracker.SetDead(true)
			u.died()
			log.Info("died", diedFields(pk))
			continue
		}
		// Before the unit counts as alive, so a task never starts from the
		// pose it died at.
		u.respawned()
		tracker.SetDead(false)
		log.Info("respawned", logging.Fields{"session_id": sessionid.Current()})
		// The server drops the radius when the player is replaced.
		if err := conn.WritePacket(&packet.RequestChunkRadius{ChunkRadius: int32(cfg.ViewDistance), MaxChunkRadius: cfg.ViewDistance}); err != nil {
			return fmt.Errorf("request chunk radius after respawn: %w", err)
		}
	}
}

// diedFields names what killed the unit: the server logs no deaths, so this
// line is the only record. The parameters are names, never positions.
func diedFields(pk packet.Packet) logging.Fields {
	f := logging.Fields{"session_id": sessionid.Current()}
	if d, ok := pk.(*packet.DeathInfo); ok {
		f["cause"] = d.Cause
		f["messages"] = d.Messages
	}
	return f
}

// openMemory is the unit's record, or nil when none is asked for. One that
// cannot be read leaves the unit without it rather than being overwritten; one
// that does not parse is moved aside and started afresh.
func openMemory(path string, log *logging.Logger) *memory.Store {
	if path == "" {
		return nil
	}
	m, err := memory.Open(path)
	if err != nil {
		log.Error("memory_unreadable", logging.Fields{"error": err.Error()})
		return nil
	}
	if aside := m.SetAside(); aside != "" {
		log.Warn("memory_set_aside", logging.Fields{"path": aside})
	}
	return m
}

// seedClock sets the time of day at the join, which the game data carries only
// for a locked day: its Time is the world's age, which a `time set` or a night
// slept through leaves hours away from the sun. A running day is unknown until
// the server's first SetTime.
func seedClock(set func(worldTime int64, dayCycle bool, lockTime int32), rules []protocol.GameRule, lockTime int32) {
	if !dayCycleOn(rules) {
		set(0, false, lockTime)
	}
}

// libraryLogSink writes what the network libraries complain about as its own
// event.
func libraryLogSink(log *logging.Logger) func(string, map[string]any) {
	return func(level string, f map[string]any) {
		f["session_id"] = sessionid.Current()
		if level == "error" {
			log.Error("library_log", f)
			return
		}
		log.Warn("library_log", f)
	}
}

func logSessionClosed(log *logging.Logger, stats *sessiondiag.Stats, lib *librarylog.Log, conn context.Context, readErr error) {
	f := stats.Fields(conn, readErr)
	f["session_id"] = sessionid.Current()
	if last := lib.Last(); last != "" {
		f["last_library_error"] = last
	}
	log.Warn("session_closed", f)
}

// skinClientData is the appearance half of the login. The arm size and
// resource patch go with the texture because a slim skin, such as the sheriff
// theme, is otherwise drawn on the wide model with its arm texture misplaced.
func skinClientData(s skin.Skin) login.ClientData {
	return login.ClientData{
		SkinID:            s.ID,
		SkinData:          s.Data,
		SkinImageWidth:    s.Width,
		SkinImageHeight:   s.Height,
		ArmSize:           s.ArmSize(),
		SkinResourcePatch: s.ResourcePatch(),
	}
}

// unitSkinFor picks what the unit wears. A headless client uploads no skin of
// its own, and without one it joins as a black silhouette under a fresh skin
// ID every connect. A hand-painted file wins, then the deployment's theme,
// then the role's outfit; a bad file is logged and skipped so a typo cannot
// keep a unit out of the world.
func unitSkinFor(cfg config.Config, log *logging.Logger) skin.Skin {
	custom, found, err := skin.Override(cfg.SkinDir, cfg.Username)
	if err != nil {
		log.Error("skin_override_invalid", logging.Fields{"error": err.Error()})
	}
	if found {
		return custom
	}
	if themed, ok := skin.ForTheme(cfg.Username, cfg.SkinTheme); ok {
		return themed
	}
	persona := skin.Persona{Role: cfg.SkinRole}
	if cfg.Role.IsWarrior() {
		persona = skin.Persona{Role: "warrior", SquadRole: string(cfg.Role)}
	}
	return skin.ForPersona(cfg.Username, persona)
}
