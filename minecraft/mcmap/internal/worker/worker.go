// Package worker runs the map's refresh cycle: mirror the world, then render
// each dimension from the mirror.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/generations"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/history"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/markers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/mirror"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/players"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/schedule"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/structures"
)

var (
	metricSnapshots = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "mcmap_snapshots_total",
		Help: "Refresh cycles, by what happened to the world snapshot.",
	}, []string{"result"})
	metricSnapshotAt = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "mcmap_snapshot_last_success_timestamp_seconds",
		Help: "When the mirror last matched the server's saved world.",
	})
	metricSnapshotBytes = promauto.NewCounter(prometheus.CounterOpts{
		Name: "mcmap_snapshot_bytes_total",
		Help: "World file bytes fetched from the bridge.",
	})
	metricSnapshotSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "mcmap_snapshot_duration_seconds",
		Help: "How long the last successful snapshot took end to end.",
	})
	metricRenderAt = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "mcmap_render_last_success_timestamp_seconds",
		Help: "When a dimension's tiles were last brought up to date.",
	}, []string{"dimension"})
	metricRenderSeconds = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "mcmap_render_duration_seconds",
		Help: "How long a dimension's last successful render took.",
	}, []string{"dimension"})
	metricRenderFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "mcmap_render_failures_total",
		Help: "Renders that failed, by dimension.",
	}, []string{"dimension"})
	metricBiomePanics = promauto.NewCounter(prometheus.CounterOpts{
		Name: "mcmap_biomes_panics_total",
		Help: "Biome readings that panicked and were abandoned; the rest of the cycle went on.",
	})
	metricFloorPanics = promauto.NewCounter(prometheus.CounterOpts{
		Name: "mcmap_layers_floor_panics_total",
		Help: "Readings of the Nether's floors that panicked and were abandoned; the rest of the cycle went on.",
	})
	metricSurveyPanics = promauto.NewCounter(prometheus.CounterOpts{
		Name: "mcmap_structures_survey_panics_total",
		Help: "Structure surveys that panicked and were abandoned; the structures of the last survey that worked are still served.",
	})
)

// Census counts the chunks in a freshly mirrored world.
type Census interface {
	Take(ctx context.Context, dbDir string, at time.Time) (chunks.Report, error)
}

// Keeper retains complete copies of the mirrored world, so that the mirror
// being overwritten by a damaged snapshot is no longer the loss of the last
// near-current copy of the world.
type Keeper interface {
	Capture(ctx context.Context, src string, at time.Time, health generations.Health) (generations.Outcome, error)
}

// Marker reads what is worth a mark on the map out of the mirrored world.
type Marker interface {
	Extract(ctx context.Context, dbDir string, at time.Time) (markers.Stats, error)
}

// PlayerReader reads the players' records out of the mirrored world.
type PlayerReader interface {
	Extract(ctx context.Context, dbDir string, at time.Time) (players.Stats, error)
}

// Surveyor reads the structures of a freshly mirrored world.
type Surveyor interface {
	Take(ctx context.Context, worldDir string, at time.Time) (structures.Survey, error)
}

// BiomeReader reads the biomes of a freshly mirrored world. chunks is how
// many chunks the count found in it, or -1 if nothing counted them.
type BiomeReader interface {
	Extract(ctx context.Context, dbDir string, at time.Time, chunks int) (biomes.Stats, error)
}

// LayerView opens the mirrored world for the cave and level views to draw
// from, as the world of the version given.
type LayerView interface {
	Refresh(dbDir, version string) error
}

// ContainerView reads single containers from whichever snapshot it was last
// given.
type ContainerView interface {
	Refresh(dbDir string, at time.Time) error
}

// FloorReader reads the floors of the Nether under each of its levels.
// chunks is how many chunks the count found, or -1.
type FloorReader interface {
	Extract(ctx context.Context, dbDir string, at time.Time, chunks int) (layers.FloorStats, error)
}

// Historian keeps the map as it is drawn, once a day. It is offered every
// cycle's map and is the one that knows whether the day is already held.
type Historian interface {
	Capture(ctx context.Context, at time.Time) (history.Result, error)
}

type Syncer interface {
	Sync(ctx context.Context) (mirror.Stats, error)
}

type Worker struct {
	Syncer   Syncer
	Renderer render.Renderer
	// MirrorDir holds the world directories; MapsDir one directory of tiles
	// per dimension.
	MirrorDir string
	MapsDir   string
	Level     string
	Quiet     schedule.Quiet
	// Lead is how long before a quiet window the map already stays away: the
	// longest a snapshot started now could still be holding the world.
	Lead time.Duration
	// LastJoin, if set, is when a player last joined. A cycle is held back
	// until JoinSettle after it, by no more than maxSettle however often
	// players come and go.
	LastJoin   func() time.Time
	JoinSettle time.Duration
	maxSettle  time.Duration
	// LiveReady reports whether the map's live feed delivered a valid record.
	// LiveStartWait bounds how long the first refresh waits for that record.
	LiveReady     func() bool
	LiveStartWait time.Duration
	// RenderTimeout bounds one dimension's render; zero means no bound.
	RenderTimeout time.Duration
	// NetherLevels are extra cuts of the nether, each rendered into a
	// directory of its own after everything else in the cycle, so that one
	// that is slow or broken costs the default maps and the passes after
	// them nothing. LevelBudget bounds all of them together, so that what
	// they can hold the next cycle back by does not grow with their number;
	// zero means no bound.
	NetherLevels []render.NetherLevel
	LevelBudget  time.Duration
	Status       *Status
	Logger       *slog.Logger
	// Census, if set, counts the world's chunks after every snapshot.
	Census Census
	// Keeper, if set, retains the snapshots the Census found whole. It
	// needs the Census: without a count nothing can say a snapshot is safe
	// to make the restore point.
	Keeper Keeper
	// Markers, if set, reads the world's beds, containers and named mobs
	// after every snapshot.
	Markers Marker
	// Players, if set, reads the players' records after every snapshot.
	Players PlayerReader
	// Structures, if set, reads the world's structures after every
	// snapshot. SurveyTimeout bounds one reading; zero means no bound.
	Structures    Surveyor
	SurveyTimeout time.Duration
	// Biomes, if set, reads the world's biomes after every snapshot that
	// has generated something new. It bounds its own time.
	Biomes BiomeReader
	// History, if set, is offered the map after every cycle in which all
	// of it was drawn.
	History Historian
	// Containers, if set, is pointed at every snapshot, for the reads made
	// of single containers on request.
	Containers ContainerView
	// Layers, if set, is pointed at each snapshot that changed the world,
	// which is a new version of every tile it has kept. Floors, if set,
	// reads the Nether's floors after the biomes, gated as they are.
	Layers LayerView
	Floors FloorReader

	// layersOpened is whether Layers has been given a world at all, and
	// layersRetry that the last opening failed and is to be made again.
	layersOpened, layersRetry bool
	// clock replaces time.Now in tests.
	clock func() time.Time
}

// quiet reports whether a snapshot started now would be inside a quiet
// window or could still be holding the world when one begins.
func (w *Worker) quiet(now time.Time) bool {
	if !w.Quiet.Contains(now) && !w.Quiet.Contains(now.Add(w.Lead)) {
		return false
	}
	metricSnapshots.WithLabelValues("quiet").Inc()
	w.Logger.Info("refresh skipped: inside or too close to a quiet window")
	return true
}

// Status is what the last cycles achieved, for the web page to report.
type Status struct {
	mu         sync.Mutex
	snapshotAt time.Time
	renderedAt map[string]time.Time
	problem    string
}

type StatusSnapshot struct {
	SnapshotAt time.Time
	RenderedAt map[string]time.Time
	// Problem is which stage the last cycle failed in: "renderer" (it could
	// not be made ready), "snapshot" or "render", or empty. The detail goes to the log only: it names internal
	// addresses and paths, and this value is served to browsers.
	Problem string
}

func (s *Status) Snapshot() StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatusSnapshot{SnapshotAt: s.snapshotAt, RenderedAt: maps.Clone(s.renderedAt), Problem: s.problem}
}

// MarkProblem records which stage is failing; empty clears it.
func (s *Status) MarkProblem(stage string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.problem = stage
}

// MarkRendered records a render that finished at t. It is also how the
// service restores what an earlier run left on disk.
func (s *Status) MarkRendered(dimension string, t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.renderedAt == nil {
		s.renderedAt = map[string]time.Time{}
	}
	s.renderedAt[dimension] = t
}

func (s *Status) set(fn func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

// Outcome is how a cycle ended, which decides how soon the next one runs.
type Outcome int

const (
	Applied Outcome = iota
	Quiet
	Busy
	Failed
)

func (o Outcome) String() string {
	return [...]string{"applied", "quiet", "busy", "failed"}[o]
}

// defaultMaxSettle is the longest joins hold a refresh back: a player whose
// client keeps reconnecting must not stop the map being refreshed.
const defaultMaxSettle = 5 * time.Minute

const defaultLiveStartWait = time.Minute

func (w *Worker) waitForLive(ctx context.Context) bool {
	if w.LiveReady == nil {
		return true
	}
	wait := w.LiveStartWait
	if wait == 0 {
		wait = defaultLiveStartWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !w.LiveReady() {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-tick.C:
		}
	}
	return true
}

// settle waits out the time after a join, and says false if ctx ended first.
func (w *Worker) settle(ctx context.Context) bool {
	if w.LastJoin == nil {
		return true
	}
	limit := w.maxSettle
	if limit == 0 {
		limit = defaultMaxSettle
	}
	deadline := time.Now().Add(limit)
	for waited := false; ; waited = true {
		last := w.LastJoin()
		wait := min(time.Until(last.Add(w.JoinSettle)), time.Until(deadline))
		if last.IsZero() || wait <= 0 {
			return true
		}
		if !waited {
			w.Logger.Info("refresh held back: a player has just joined")
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}

// retryAfter is how soon a cycle that mirrored nothing is tried again.
const retryAfter = time.Minute

// Run waits for the live feed's first record when configured, then cycles
// until ctx ends, sooner after a cycle that got nowhere.
func (w *Worker) Run(ctx context.Context, interval time.Duration) {
	if !w.waitForLive(ctx) {
		return
	}
	failures := 0
	for {
		if !w.settle(ctx) {
			return
		}
		outcome := w.Cycle(ctx, time.Now())
		if outcome == Failed {
			failures++
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(nextDelay(outcome, failures, interval, retryAfter)):
		}
	}
}

// nextDelay is the wait before the next cycle. A refusal is usually over in
// seconds (another copy finishing), so it is retried soon. So is a first
// failure (a bridge still connecting after a restart), but each failure
// after that doubles the wait up to the normal pace: a fault that does not
// clear must not turn into a pause of the live world every minute. A quiet
// window ends on the clock, so it keeps the normal pace.
func nextDelay(outcome Outcome, failures int, interval, retry time.Duration) time.Duration {
	switch outcome {
	case Busy:
		return min(interval, retry)
	case Failed:
		delay := retry
		for i := 1; i < failures && delay < interval; i++ {
			delay *= 2
		}
		return min(interval, delay)
	}
	return interval
}

func (w *Worker) render(ctx context.Context, dimension string) error {
	if w.RenderTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, w.RenderTimeout)
		defer cancel()
	}
	return w.Renderer.Render(ctx, filepath.Join(w.MirrorDir, w.Level), dimension, filepath.Join(w.MapsDir, dimension), 0)
}

// levels renders the extra cuts of the nether, last, from this goroutine.
// A level is reported under the name of its directory in the render metrics,
// so a dashboard that watches the dimensions is unchanged and the levels
// are told apart from them. A failure is counted and logged and goes no
// further: the page is not told of a problem, since the map it shows is the
// whole of what the default maps drew, and the level that failed keeps the
// tiles of its last good render. A level the budget cut off, or left no time
// to start, is a failure like any other and is tried again next cycle.
func (w *Worker) levels(ctx context.Context, now time.Time) {
	budget := ctx
	if w.LevelBudget > 0 {
		var cancel context.CancelFunc
		budget, cancel = context.WithTimeout(ctx, w.LevelBudget)
		defer cancel()
	}
	for _, level := range w.NetherLevels {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		name := level.Dir()
		err := budget.Err()
		if err != nil {
			err = fmt.Errorf("not started, the levels' time for this cycle ran out: %w", err)
		} else {
			err = w.Renderer.Render(budget, filepath.Join(w.MirrorDir, w.Level), "nether", filepath.Join(w.MapsDir, name), level.TopY)
		}
		if err != nil {
			metricRenderFailures.WithLabelValues(name).Inc()
			w.Logger.Error("render failed", "dimension", name, "top_y", level.TopY, "error", err)
			continue
		}
		took := time.Since(started)
		metricRenderAt.WithLabelValues(name).Set(float64(now.Unix()))
		metricRenderSeconds.WithLabelValues(name).Set(took.Seconds())
		w.Logger.Info("rendered", "dimension", name, "top_y", level.TopY, "seconds", took.Seconds())
		w.Status.MarkRendered(name, now)
	}
}

// Cycle runs one refresh. now is passed in so the quiet windows and the
// recorded times come from one reading of the clock.
func (w *Worker) Cycle(ctx context.Context, now time.Time) Outcome {
	if w.quiet(now) {
		return Quiet
	}
	clock := w.clock
	if clock == nil {
		clock = time.Now
	}

	// A renderer that cannot run costs the pictures only. The snapshot is
	// still taken: the retained copies are what a lost world is recovered
	// from.
	began := clock()
	unready := w.Renderer.Prepare(ctx)
	if unready != nil {
		w.Logger.Error("renderer unavailable; the world is still copied and kept, and nothing is drawn", "error", unready)
	}
	// Preparing can mean a download that hangs for minutes, long enough to
	// carry the snapshot into a window that was clear when the cycle began.
	if w.quiet(now.Add(clock().Sub(began))) {
		return Quiet
	}

	stats, err := w.Syncer.Sync(ctx)
	switch {
	case errors.Is(err, mirror.ErrBusy):
		metricSnapshots.WithLabelValues("busy").Inc()
		w.Logger.Info("refresh skipped: the bridge is busy or saving is paused elsewhere")
		return Busy
	case err != nil:
		metricSnapshots.WithLabelValues("failed").Inc()
		w.Logger.Error("snapshot failed", "error", err)
		w.Status.MarkProblem("snapshot")
		return Failed
	}
	metricSnapshots.WithLabelValues("ok").Inc()
	metricSnapshotAt.Set(float64(now.Unix()))
	metricSnapshotBytes.Add(float64(stats.Bytes))
	metricSnapshotSeconds.Set(stats.Duration.Seconds())
	w.Logger.Info("snapshot applied", "files", stats.Files, "fetched", stats.Fetched, "removed", stats.Removed, "bytes", stats.Bytes, "seconds", stats.Duration.Seconds())
	w.Status.set(func(s *Status) { s.snapshotAt = now })
	report, counted := w.census(ctx, now)
	w.keep(ctx, now, report, counted)
	w.mark(ctx, now)
	w.players(ctx, now)
	w.openLayers(stats, now)
	w.openContainers(now)

	if unready != nil {
		for _, dimension := range render.Dimensions {
			metricRenderFailures.WithLabelValues(dimension).Inc()
		}
		w.Status.MarkProblem("renderer")
	} else {
		w.draw(ctx, now)
	}
	w.biomes(ctx, now, report, counted)
	w.floors(ctx, now, report, counted)
	w.survey(ctx, now)
	if unready == nil {
		w.levels(ctx, now)
	}
	return Applied
}

// draw renders every dimension and, where all of them drew, keeps the day.
func (w *Worker) draw(ctx context.Context, now time.Time) {
	problem := ""
	for _, dimension := range render.Dimensions {
		started := time.Now()
		err := w.render(ctx, dimension)
		if err != nil {
			metricRenderFailures.WithLabelValues(dimension).Inc()
			w.Logger.Error("render failed", "dimension", dimension, "error", err)
			problem = "render"
			continue
		}
		took := time.Since(started)
		metricRenderAt.WithLabelValues(dimension).Set(float64(now.Unix()))
		metricRenderSeconds.WithLabelValues(dimension).Set(took.Seconds())
		w.Logger.Info("rendered", "dimension", dimension, "seconds", took.Seconds())
		w.Status.MarkRendered(dimension, now)
	}
	w.Status.MarkProblem(problem)
	if problem == "" {
		w.remember(ctx, now)
	}
}

// census runs before the renders, which take minutes: a world losing
// chunks is the one thing this service sees that cannot wait for them. Its
// failure is logged and counted but stops nothing else, and is reported
// here because what it found decides whether the snapshot is retained.
func (w *Worker) census(ctx context.Context, now time.Time) (chunks.Report, bool) {
	if w.Census == nil {
		return chunks.Report{}, false
	}
	r, err := w.Census.Take(ctx, filepath.Join(w.MirrorDir, w.Level, "db"), now)
	if err != nil {
		w.Logger.Error("chunk census failed", "error", err)
		return chunks.Report{}, false
	}
	if lost := r.TotalLost(); lost > 0 {
		attrs := []any{"lost", lost, "missing_now", r.TotalMissing()}
		for _, d := range chunks.Dimensions {
			attrs = append(attrs, d.Name(), r.Lost[d])
		}
		// Block coordinates, which is what a player or the map shows.
		if len(r.Sample) > 0 {
			first := r.Sample[0]
			attrs = append(attrs, "first_dimension", first.Dim.Name(), "block_x", first.X*16, "block_z", first.Z*16)
		}
		w.Logger.Error("world has lost chunks", attrs...)
		return r, true
	}
	w.Logger.Info("chunk census", "overworld", r.Present[chunks.Overworld], "nether", r.Present[chunks.Nether], "end", r.Present[chunks.End])
	return r, true
}

// keep retains the snapshot just mirrored, before the renders, so the copy
// is on the volume as early as it can be. A snapshot only becomes the
// restore point once the census has proved it whole: a count that found
// chunks lost, or one that could not run at all, is no basis for replacing
// a world that was proved whole 15 minutes ago.
func (w *Worker) keep(ctx context.Context, now time.Time, r chunks.Report, counted bool) {
	if w.Keeper == nil {
		return
	}
	if !counted {
		w.Logger.Warn("snapshot not retained: nothing counted this world")
		return
	}
	health := generations.Whole
	if r.TotalLost() > 0 {
		health = generations.Damaged
	}
	outcome, err := w.Keeper.Capture(ctx, w.MirrorDir, now, health)
	if err != nil {
		// The generations already held are untouched by a failure here, so
		// the restore point is older than it could be, never absent.
		w.Logger.Error("snapshot not retained", "error", err)
		return
	}
	w.Logger.Info("snapshot retained", "outcome", string(outcome))
}

// mark reads the world's markers once the count and the retained copy are
// done, so that neither of the two things that protect the world ever waits
// on something that only decorates the map. It bounds its own time, and its
// failure leaves the markers of the snapshot before on the page.
func (w *Worker) mark(ctx context.Context, now time.Time) {
	if w.Markers == nil {
		return
	}
	started := time.Now()
	stats, err := w.Markers.Extract(ctx, filepath.Join(w.MirrorDir, w.Level, "db"), now)
	if err != nil {
		w.Logger.Error("markers not read", "error", err)
		return
	}
	w.Logger.Info("markers read", "beds", stats.Beds, "containers", stats.Containers, "mobs", stats.Mobs, "skipped", stats.Skipped, "seconds", time.Since(started).Seconds())
}

// players reads the player records, which are small and cheap to read, and
// whose failure costs only the details panel.
func (w *Worker) players(ctx context.Context, now time.Time) {
	if w.Players == nil {
		return
	}
	stats, err := w.Players.Extract(ctx, filepath.Join(w.MirrorDir, w.Level, "db"), now)
	if err != nil {
		w.Logger.Error("player records not read", "error", err)
		return
	}
	w.Logger.Info("player records read", "players", stats.Players, "skipped", stats.Skipped)
}

// remember offers the map just drawn to the history, straight after the
// renders and from this goroutine, so that no tile is being rewritten while
// it is read. A day that could not be kept is logged and counted and costs
// nothing else: the next cycle offers the map again.
func (w *Worker) remember(ctx context.Context, now time.Time) {
	if w.History == nil {
		return
	}
	started := time.Now()
	r, err := w.History.Capture(ctx, now)
	if err != nil {
		w.Logger.Error("map history not kept", "error", err)
		return
	}
	if r.Skipped {
		return
	}
	w.Logger.Info("map history kept", "day", r.Day, "tiles", r.Tiles, "changed", r.Changed, "markers", r.Markers, "new_bytes", r.NewBytes, "seconds", time.Since(started).Seconds())
}

// survey runs last. Structures change only when new chunks are generated,
// so the count, the retained copy and the tiles are all worth more sooner,
// and a survey that fails or runs out of time costs none of them: the page
// keeps the structures of the last one that worked.
func (w *Worker) survey(ctx context.Context, now time.Time) {
	if w.Structures == nil {
		return
	}
	// A survey reads every actor and block entity a game this code does
	// not control has written, over a hundred thousand records a cycle. A
	// panic over one of them would otherwise end the server, and end it
	// again on every start for as long as the record is there.
	defer func() {
		if p := recover(); p != nil {
			metricSurveyPanics.Inc()
			w.Logger.Error("structure survey panicked; the structures of the last one that worked are kept", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	if w.SurveyTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, w.SurveyTimeout)
		defer cancel()
	}
	started := time.Now()
	s, err := w.Structures.Take(ctx, filepath.Join(w.MirrorDir, w.Level), now)
	if err != nil {
		w.Logger.Error("structure survey failed", "error", err)
		return
	}
	recorded, predicted := 0, 0
	for _, layer := range s.Layers {
		recorded += len(layer.Recorded) + layer.RecordedMore
		predicted += len(layer.Predicted) + layer.PredictedMore
	}
	w.Logger.Info("structures surveyed", "recorded", recorded, "predicted", predicted,
		"seed", s.Check.State, "agree", s.Check.Agree, "disagree", s.Check.Disagree, "findings", s.Check.Total,
		"areas", s.Areas, "malformed", s.Malformed, "unknown", s.Unknown, "over_limit", s.OverLimit,
		"seconds", time.Since(started).Seconds())
}

// biomes runs after the count, the retained copy and the tiles, none of
// which wait on an overlay, and before the survey, so that whatever the
// survey works out can ask what biome a block is in as of this snapshot. A
// reading that fails or runs out of time costs none of them: the page
// keeps the biomes of the last one that worked.
func (w *Worker) biomes(ctx context.Context, now time.Time, r chunks.Report, counted bool) {
	if w.Biomes == nil {
		return
	}
	// A reading walks files written by a game this code does not control;
	// a panic here would otherwise end the server and every other pass.
	defer func() {
		if p := recover(); p != nil {
			metricBiomePanics.Inc()
			w.Logger.Error("biome reading panicked", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	total := -1
	if counted {
		total = 0
		for _, n := range r.Present {
			total += n
		}
	}
	started := time.Now()
	stats, err := w.Biomes.Extract(ctx, filepath.Join(w.MirrorDir, w.Level, "db"), now, total)
	if err != nil {
		w.Logger.Error("biomes not read", "error", err)
		return
	}
	if stats.Unchanged {
		w.Logger.Info("biomes unchanged: nothing generated since the last reading", "chunks", stats.Chunks)
		return
	}
	w.Logger.Info("biomes read", "chunks", stats.Chunks, "kinds", stats.Kinds, "unknown", stats.Unknown,
		"malformed", stats.Malformed, "out_of_range", stats.OutOfRange, "over_limit", stats.OverLimit,
		"coarsened", stats.Coarsened, "kinds_left_out", stats.KindsLeftOut, "unindexed", stats.Unindexed,
		"seconds", time.Since(started).Seconds())
}

// openContainers gives the container reader the snapshot just applied. One
// it cannot open leaves it on the last.
func (w *Worker) openContainers(now time.Time) {
	if w.Containers == nil {
		return
	}
	if err := w.Containers.Refresh(filepath.Join(w.MirrorDir, w.Level, "db"), now); err != nil {
		w.Logger.Error("containers not opened on the new snapshot; they are read from the last", "error", err)
	}
}

// openLayers gives the cave views the snapshot just applied. A snapshot
// that fetched and removed nothing left the world as it was, and the
// pictures kept of it stand: an idle world costs the cache nothing.
func (w *Worker) openLayers(stats mirror.Stats, now time.Time) {
	if w.Layers == nil || (w.layersOpened && !w.layersRetry && stats.Fetched == 0 && stats.Removed == 0) {
		return
	}
	version := strconv.FormatInt(now.Unix(), 36)
	if err := w.Layers.Refresh(filepath.Join(w.MirrorDir, w.Level, "db"), version); err != nil {
		w.Logger.Error("cave views not opened on the new snapshot; they keep the last", "error", err)
		w.layersRetry = true
		return
	}
	w.layersOpened, w.layersRetry = true, false
}

// floors reads the Nether's floors, after the biomes and before the
// survey. A reading that fails or runs out of time costs nothing else: the
// page keeps the floors of the last one that worked.
func (w *Worker) floors(ctx context.Context, now time.Time, r chunks.Report, counted bool) {
	if w.Floors == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			metricFloorPanics.Inc()
			w.Logger.Error("floor reading panicked", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	// The Nether's own count: the floors change when its chunks do, and the
	// whole world's moves with every step taken in the overworld.
	total := -1
	if counted {
		total = r.Present[chunks.Nether]
	}
	started := time.Now()
	stats, err := w.Floors.Extract(ctx, filepath.Join(w.MirrorDir, w.Level, "db"), now, total)
	if err != nil {
		w.Logger.Error("floors not read", "error", err)
		return
	}
	if stats.Unchanged {
		w.Logger.Info("floors unchanged: nothing generated since the last reading", "chunks", stats.Chunks)
		return
	}
	w.Logger.Info("floors read", "chunks", stats.Chunks, "seconds", time.Since(started).Seconds())
}
