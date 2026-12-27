// Command mcmap serves a web map of a Bedrock world, kept current from the
// running server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/allowlist"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/generations"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/history"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/icons"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/live"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/markers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/mirror"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/operators"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/pack"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/players"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render/native"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/server"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/structures"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/trails"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/worker"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/web"
	"github.com/jdwillmsen/gameops/minecraft/pkg/xbox"
)

// A waiting login is a couple of hundred bytes, so this costs a few megabytes
// at worst. It is sized so that pushing a real login out of the table takes
// hundreds of requests a second for as long as the player is typing.
const maxPendingLogins = 10_000

// A marker scan of the full world takes about nine seconds at a whole CPU.
// One still running after this is given up, so that the renders behind it
// are never held for longer.
const markerScanTimeout = 2 * time.Minute

// playerReadTimeout bounds reading the player records, of which there are
// a few dozen.
const playerReadTimeout = time.Minute

// Reading the full world's biomes takes about ten seconds at a whole CPU.
// One still running after this is given up, and the last reading stands.
const biomeReadTimeout = 2 * time.Minute

// Reading the Nether's floors for all its levels takes about ten seconds at
// a whole CPU. One still running after this is given up, and the last
// reading stands.
const layerFloorTimeout = 2 * time.Minute

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	// The pack steps run as an init container on the game server's pod.
	// They are dispatched ahead of the service's configuration so that
	// nothing the service needs can become something the server waits for.
	if len(os.Args) > 1 && (os.Args[1] == "install-pack" || os.Args[1] == "uninstall-pack") {
		os.Exit(pack.Run(os.Args[1], os.Getenv, logger))
	}
	if len(os.Args) > 1 && os.Args[1] == "backfill" {
		if err := runBackfill(os.Getenv, logger); err != nil {
			logger.Error("backfill failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if err := run(logger); err != nil {
		logger.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	mirrorDir := filepath.Join(cfg.DataDir, "mirror")
	renderer, mapsDir := newRenderer(cfg, logger)
	for _, dir := range []string{mirrorDir, mapsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	status := &worker.Status{}
	rendered := slices.Clone(render.Dimensions)
	for _, level := range cfg.NetherLevels {
		rendered = append(rendered, level.Dir())
	}
	for _, name := range rendered {
		if at, ok := renderer.RenderedAt(filepath.Join(mapsDir, name)); ok {
			status.MarkRendered(name, at)
		}
	}

	// A ledger that cannot be read stops the service rather than starting
	// over: an empty one would take a damaged world as the new normal.
	ledger, err := chunks.OpenLedger(filepath.Join(cfg.DataDir, "chunks", "seen.bin"))
	if err != nil {
		return err
	}
	census := &chunks.Census{WorkDir: filepath.Join(cfg.DataDir, "chunks"), Ledger: ledger}
	census.Publish()

	// Retained world copies, on the same volume as the mirror so that a
	// generation is links to the mirror's files rather than a second copy
	// of them. A store that cannot be opened stops the service: running on
	// with no restore point is the state this exists to end.
	keeper, err := generations.Open(filepath.Join(cfg.DataDir, "generations"), logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	w := &worker.Worker{
		Syncer: &mirror.Mirror{
			Root:  mirrorDir,
			URL:   cfg.BridgeURL,
			Token: cfg.BridgeToken,
			// Longer than the bridge will ever hold saving for one caller, so
			// the bridge's own limit is the one that ends a stalled copy.
			HTTP:   &http.Client{Timeout: 7 * time.Minute},
			Logger: logger,
		},
		Renderer:  renderer,
		MirrorDir: mirrorDir,
		MapsDir:   mapsDir,
		Level:     cfg.Level,
		Quiet:     cfg.Quiet,
		// The bridge waits up to 30s for the save and then holds for at most
		// five minutes; a snapshot started now is over within this.
		Lead:          6 * time.Minute,
		RenderTimeout: 3 * time.Hour,
		NetherLevels:  cfg.NetherLevels,
		// An extra cut of a world the default render has just read is a
		// fraction of that render's work, seconds each; all of them taking
		// this long are stuck, and the next cycle is due.
		LevelBudget: 10 * time.Minute,
		Status:      status,
		Logger:      logger,
		Census:      census,
		Keeper:      keeper,
	}
	var marked *markers.Store
	if cfg.Markers {
		marked = markers.NewStore()
		w.Markers = &markers.Extractor{WorkDir: filepath.Join(cfg.DataDir, "markers"), Store: marked, Timeout: markerScanTimeout}
	}
	// Only admins may open a container, so with admin off nothing reads one.
	var containers *markers.Reader
	if cfg.Markers && cfg.Admin {
		containers = &markers.Reader{WorkDir: filepath.Join(cfg.DataDir, "containers")}
		defer containers.Close()
		// What the mirror holds from before this start can be read at once.
		if err := containers.Refresh(filepath.Join(mirrorDir, cfg.Level, "db"), time.Time{}); err != nil {
			logger.Info("containers wait for the first snapshot", "reason", err.Error())
		}
		w.Containers = containers
	}
	// Cheap, so it needs no switch: it reads a few dozen small records.
	playerStore := &players.Store{}
	w.Players = &players.Extractor{WorkDir: filepath.Join(cfg.DataDir, "players"), Store: playerStore, Timeout: playerReadTimeout}
	// A directory of its own: the survey clears what a killed run left
	// there, and the chunk count does the same in its own.
	var surveyor *structures.Surveyor
	if cfg.Structures {
		surveyor = &structures.Surveyor{
			WorkDir:       filepath.Join(cfg.DataDir, "structures"),
			Predictors:    structures.Predictors,
			StructureSeed: cfg.StructureSeed,
			Withheld:      cfg.StructuresWithheld,
			Background:    ctx,
			Logger:        logger,
		}
		// Beside the survey's directory and not in it: the survey clears
		// its own, and this has to outlast a restart.
		if cfg.StructureSeedSearch {
			surveyor.SeedFile = filepath.Join(cfg.DataDir, "structure-seed.json")
		}
		w.Structures = surveyor
		// A survey takes about ten seconds on the FWB world. One that has
		// not finished in this long is stuck, and the next cycle is due.
		w.SurveyTimeout = 5 * time.Minute
	}
	// A directory of its own, as each reader of the world has. The last
	// reading is kept there, so the overlay is served from the first
	// request after a restart and not from the end of the first cycle.
	var biomeStore *biomes.Store
	if cfg.Biomes {
		biomeStore = &biomes.Store{}
		reader := &biomes.Extractor{WorkDir: filepath.Join(cfg.DataDir, "biomes"), Store: biomeStore, Timeout: biomeReadTimeout, Logger: logger}
		reader.Load()
		w.Biomes = reader
	}
	// The cave and level views draw from the mirrored world on request, and
	// the Nether's floors are read after each snapshot for its topography.
	// Both have directories of their own: opening a view clears what a
	// killed run left in its directory.
	var caves *layers.Service
	var floorStore *layers.FloorStore
	if cfg.Layers {
		var tint func() layers.Biomes
		if biomeStore != nil {
			tint = func() layers.Biomes {
				if world := biomeStore.World(); world != nil {
					return world
				}
				return nil
			}
		}
		caves = layers.NewService(layers.Config{
			WorkDir:    filepath.Join(cfg.DataDir, "layers", "serve"),
			CacheBytes: cfg.LayersCacheMB << 20,
			MaxRenders: cfg.LayersMaxRenders,
			Biomes:     tint,
			Logger:     logger,
		})
		defer caves.Close()
		// What the mirror holds from before this start can be drawn at once.
		if err := caves.Refresh(filepath.Join(mirrorDir, cfg.Level, "db"), strconv.FormatInt(time.Now().Unix(), 36)); err != nil {
			logger.Info("cave views wait for the first snapshot", "reason", err.Error())
		}
		w.Layers = caves
		cuts := []int{cfg.NetherTopY}
		for _, level := range cfg.NetherLevels {
			cuts = append(cuts, level.TopY)
		}
		floorStore = &layers.FloorStore{}
		floors := &layers.FloorExtractor{WorkDir: filepath.Join(cfg.DataDir, "layers", "floors"), Levels: cuts, Store: floorStore, Timeout: layerFloorTimeout, Logger: logger}
		floors.Load()
		w.Floors = floors
	}
	// The biomes are read before the survey in each cycle, so a site is
	// judged by the biome of the snapshot it is in, or of the last one
	// that was read if this one could not be.
	if surveyor != nil && biomeStore != nil {
		surveyor.Biomes = func(d chunks.Dimension, x, z int32) (uint32, bool) {
			biome, ok := biomeStore.At(d, x, z)
			return biome.ID, ok
		}
	}
	// A history that cannot be opened stops the service, as the other
	// things that cannot be rebuilt do: running on would quietly keep no
	// days, and a day not kept cannot be kept later.
	past, err := openHistory(cfg, mapsDir, renderer, marked, logger)
	if err != nil {
		return err
	}
	if past != nil {
		w.History = past
	}
	var wg sync.WaitGroup
	layer, seen := startLive(ctx, cfg, logger, &wg, biomeStore)
	if layer != nil {
		// A snapshot pauses saving, which a player still loading in feels.
		w.LastJoin, w.JoinSettle = layer.LastPlayerJoin, time.Minute
		w.LiveReady = layer.Ready
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.Run(ctx, cfg.Refresh)
	}()

	app := &server.Server{
		Renderer:    renderer,
		MapsDir:     mapsDir,
		World:       cfg.Level,
		Status:      status,
		Refresh:     cfg.Refresh,
		Static:      web.FS,
		Log:         logger,
		Chunks:      census,
		Generations: keeper,
		// The agent's token guards the internal API whether or not the page
		// has a login; with none configured those routes are not served.
		InternalToken: cfg.InternalToken,
		Live:          layer,
		LiveKeepalive: cfg.LiveKeepalive,
		NetherTop:     cfg.NetherTopY,
		NetherLevels:  cfg.NetherLevels,
		Quiet:         cfg.Quiet,
	}
	app.Players = playerStore
	if seen != nil {
		app.Roster = seen
	}
	if marked != nil {
		app.Markers = marked
	}
	if containers != nil {
		app.Containers = containers
	}
	if cfg.AgentURL != "" {
		app.Waypoints = markers.NewAgent(cfg.AgentURL, cfg.InternalToken)
	}
	source := &icons.Source{Ref: cfg.IconsRef, ListURL: icons.DefaultListURL, RawURL: icons.DefaultRawURL, Logger: logger,
		DirURL: icons.DefaultDirURL, State: filepath.Join(cfg.DataDir, "icons", icons.ListingState)}
	if mobs, heads := startIcons(ctx, cfg, source.Fetch, source.Fill, logger, &wg); mobs != nil {
		app.MobIcons, app.Art = mobs, mobs
		// Heads reach here from the agent, which needs the token to speak.
		if cfg.InternalToken != "" {
			app.Heads = heads
		}
	}
	if surveyor != nil {
		app.Structures = surveyor
		app.Withheld = cfg.StructuresWithheld
	}
	if biomeStore != nil {
		app.Biomes = biomeStore
	}
	if caves != nil {
		app.Layers, app.Floors = caves, floorStore
	}
	if past != nil {
		app.History = past
	}
	if recorder := startTrails(ctx, cfg, layer, &wg); recorder != nil {
		app.Trails = recorder
	}
	if cfg.Login {
		key, err := auth.LoadKey(filepath.Join(cfg.DataDir, "auth", "session.key"))
		if err != nil {
			return err
		}
		revoked, err := auth.LoadRevocations(filepath.Join(cfg.DataDir, "auth", "revoked.json"))
		if err != nil {
			return err
		}
		app.Sessions = &auth.Sessions{Key: key, TTL: cfg.SessionTTL, Now: time.Now, Revoked: revoked}
		app.Codes = &auth.Codes{TTL: 10 * time.Minute, Max: maxPendingLogins, Now: time.Now}
		if cfg.ServiceSecret != "" {
			app.Sessions.ServiceKey = auth.ServiceKey(key, cfg.ServiceSecret)
			app.Sessions.ServiceTTL = cfg.ServiceSessionTTL
			app.Sessions.ServiceSeen = server.CountServiceRequest
			app.Service = auth.NewExchange(cfg.ServiceSecret, time.Now)
		}
		if cfg.Admin {
			list, err := operators.Open(filepath.Join(cfg.DataDir, "auth", "operators.json"), operators.NewBridge(cfg.BridgeURL, cfg.BridgeToken), time.Now, logger)
			if err != nil {
				return err
			}
			wg.Add(1)
			go func() { defer wg.Done(); list.Run(ctx) }()
			app.Admin, app.Operators = true, list
		}
		if cfg.Passkeys {
			keys, err := auth.LoadPasskeys(filepath.Join(cfg.DataDir, "auth", "passkeys.json"), time.Now)
			if err != nil {
				return err
			}
			server.StartPasskeyMetrics(keys)
			cer, err := auth.NewCeremonies(cfg.PublicOrigin, cfg.PasskeyRPID, key, keys, time.Now)
			if err != nil {
				return err
			}
			app.Passkeys, app.Ceremonies = keys, cer
			// Set only here, so that with passkeys off a passkey cookie
			// is refused rather than checked against a store.
			app.Sessions.Passkeys, app.Sessions.PasskeyTTL = keys, 12*time.Hour
		}
		// Kept whether or not Xbox sign-in is on, so that turning it on
		// finds the players who have typed a code since this was shipped.
		known, err := auth.LoadKnown(filepath.Join(cfg.DataDir, "auth", "known.json"), time.Now)
		if err != nil {
			return err
		}
		app.Known = known
		if cfg.XboxLogin {
			flow, err := auth.NewXboxFlow(key, time.Now)
			if err != nil {
				return err
			}
			app.XboxFlow = flow
			app.XboxClient = xbox.New(xbox.Config{ClientID: cfg.XboxClientID, ClientSecret: cfg.XboxClientSecret, RedirectURI: cfg.PublicOrigin + "/auth/xbox/callback"})
			app.Sessions.XboxOn, app.Sessions.XboxTTL = true, auth.XboxSessionTTL
			if cfg.XboxAllowlist {
				app.Allowlist = allowlist.New(allowlist.NewBridge(cfg.BridgeURL, cfg.BridgeToken), time.Now)
			}
		}
	} else {
		logger.Warn("running with no login: anyone who can reach this port sees the whole map")
		// config has already turned both off, so what was asked for is read
		// from the environment again.
		admin, _ := strconv.ParseBool(os.Getenv("ADMIN_ENABLED"))
		passkeys, _ := strconv.ParseBool(os.Getenv("PASSKEYS_ENABLED"))
		if admin || passkeys {
			logger.Warn("admin and passkeys asked for with no login: there is no player to be an admin")
		}
		if xboxAsked, _ := strconv.ParseBool(os.Getenv("XBOX_LOGIN_ENABLED")); xboxAsked {
			logger.Warn("Xbox sign-in asked for with no login: there is no session to issue")
		}
	}

	serve := func(addr string, handler http.Handler) *http.Server {
		return &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
	}
	public, internal := serve(cfg.HTTPAddr, app.Handler()), serve(cfg.InternalAddr, app.InternalHandler())
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if layer != nil {
			// Shutdown waits for open responses and a live stream is one
			// that does not end by itself.
			layer.Hub.Close()
		}
		_ = public.Shutdown(shutdown)
		_ = internal.Shutdown(shutdown)
	}()

	logger.Info("starting", "http_addr", cfg.HTTPAddr, "internal_addr", cfg.InternalAddr, "login", cfg.Login, "level", cfg.Level, "refresh", cfg.Refresh.String(), "quiet_windows", len(cfg.Quiet), "live", cfg.Live, "markers", cfg.Markers, "waypoints", cfg.AgentURL != "", "icons", cfg.Icons, "biomes", cfg.Biomes, "layers", cfg.Layers, "trails", cfg.Trails && cfg.Live, "history", cfg.History, "service_sessions", cfg.ServiceSecret != "", "admin", cfg.Admin, "passkeys", cfg.Passkeys, "xbox", cfg.XboxLogin, "xbox_allowlist", cfg.XboxLogin && cfg.XboxAllowlist)
	errs := make(chan error, 2)
	go func() { errs <- internal.ListenAndServe() }()
	go func() { errs <- public.ListenAndServe() }()
	err = <-errs
	stop()
	wg.Wait()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// startLive begins reading player and mob positions from the bridge. With
// the layer turned off it starts nothing and returns nil, which is also what
// keeps the stream's route from being served. The roster it keeps is nil
// where it could not be loaded.
func startLive(ctx context.Context, cfg config.Config, logger *slog.Logger, wg *sync.WaitGroup, surfaces *biomes.Store) (*live.Layer, *roster.Roster) {
	if !cfg.Live {
		return nil, nil
	}
	layer := live.New(cfg.LiveTTL, cfg.LiveMaxEntities, logger)
	counters := &live.Counters{Path: filepath.Join(cfg.DataDir, "counters", "counters.json"), Logger: logger}
	// A volume that cannot be read costs the counts and nothing else: the
	// positions are worth drawing without them.
	if err := counters.Load(); err != nil {
		logger.Error("player counters could not be loaded; they are not kept", "error", err.Error())
	} else {
		layer.Counters = counters
		wg.Go(func() { counters.Run(ctx) })
	}
	seen := &roster.Roster{Path: filepath.Join(cfg.DataDir, "roster", "roster.json"), Logger: logger}
	if err := seen.Load(); err != nil {
		logger.Error("player roster could not be loaded; offline players are not listed", "error", err.Error())
		seen = nil
	} else {
		layer.Roster = seen
		wg.Go(func() { seen.Run(ctx) })
	}
	if surfaces != nil {
		layer.Surface = surfaces.Surface
	}
	source := &live.Source{
		Poller: live.NewBridge(cfg.BridgeURL, cfg.BridgeToken),
		Layer:  layer,
		Wait:   cfg.LivePollWait,
		Logger: logger,
	}
	wg.Go(func() { source.Run(ctx) })
	return layer, seen
}

// mapRenderer draws the map and lists what it drew, which history keeps.
type mapRenderer interface {
	render.Renderer
	history.Source
}

// newRenderer returns the configured renderer and the directory its maps go
// in. Each has a directory of its own, so that going back to the other one
// finds its map as it left it.
func newRenderer(cfg config.Config, logger *slog.Logger) (mapRenderer, string) {
	if cfg.Renderer == config.RendererNative {
		return &native.Renderer{
			WorkDir:    filepath.Join(cfg.DataDir, "native"),
			Workers:    cfg.ChunkProcessors,
			NetherTopY: cfg.NetherTopY,
			Logger:     logger,
		}, filepath.Join(cfg.DataDir, "maps-native")
	}
	return &render.Unmined{
		Dir:             filepath.Join(cfg.DataDir, "tools", "unmined"),
		URL:             cfg.UnminedURL,
		SHA256:          cfg.UnminedSHA256,
		HTTP:            &http.Client{Timeout: 10 * time.Minute},
		Logger:          logger,
		ChunkProcessors: cfg.ChunkProcessors,
		NetherTopY:      cfg.NetherTopY,
	}, filepath.Join(cfg.DataDir, "maps")
}

// openHistory opens the days the map has kept, to keep more from the tiles
// in mapsDir. With history turned off it opens nothing and returns nil,
// which is also what keeps the routes from being served. A day is kept
// with the markers read in the cycle that drew it, where markers are read
// at all: the scan comes before the renders and the capture after them.
func openHistory(cfg config.Config, mapsDir string, renderer history.Source, marked *markers.Store, logger *slog.Logger) (*history.Store, error) {
	if !cfg.History {
		return nil, nil
	}
	past, err := history.Open(cfg.HistoryDir, logger)
	if err != nil {
		return nil, err
	}
	past.MapsDir, past.Source = mapsDir, renderer
	past.Renderer = history.Stamp{SHA256: cfg.UnminedSHA256, NetherTopY: cfg.NetherTopY}
	if drew, ok := renderer.(interface{ Used() string }); ok {
		past.Drawn = drew.Used
	}
	if cfg.Renderer == config.RendererNative {
		past.Renderer.SHA256 = native.Version
	}
	if marked != nil {
		past.Markers = marked.Scanned
	}
	return past, nil
}

// startTrails begins keeping players' positions from the live layer. With
// trails turned off, or no live layer to take positions from, it starts
// nothing and returns nil, which is also what keeps the route from being
// served.
func startTrails(ctx context.Context, cfg config.Config, layer *live.Layer, wg *sync.WaitGroup) *trails.Recorder {
	if !cfg.Trails || layer == nil {
		return nil
	}
	recorder := trails.New(cfg.TrailMaxAge, cfg.TrailMaxPoints)
	// The pack samples once a second, so asking more often finds nothing.
	wg.Go(func() { recorder.Run(ctx, layer.Store, time.Second) })
	return recorder
}

// startIcons begins filling the mob icons, and the marker pictures and
// names fetched with them, from the volume or from their source, and
// returns at once with the set still empty: the fetch is on
// its own goroutine, and neither the listeners nor the snapshot cycle wait
// for it. With icons turned off it starts nothing and returns nil.
func startIcons(ctx context.Context, cfg config.Config, fetch func(context.Context) (icons.Set, error), fill func(context.Context, []string, map[string]icons.Recipe) (icons.Set, error), logger *slog.Logger, wg *sync.WaitGroup) (*icons.Mobs, *icons.Heads) {
	if !cfg.Icons {
		return nil, nil
	}
	mobs := &icons.Mobs{Dir: filepath.Join(cfg.DataDir, "icons"), Ref: cfg.IconsRef, Fetch: fetch, Fill: fill, Logger: logger}
	wg.Go(func() { mobs.Run(ctx) })
	return mobs, &icons.Heads{}
}
