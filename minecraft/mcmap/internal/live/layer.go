package live

import (
	"encoding/json"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
)

// maxBlock is past the edge of any Bedrock world, and keeps a block
// coordinate inside 32 bits.
const maxBlock = 32_000_000

// Layer is the live picture and the browsers watching it.
type Layer struct {
	Store *Store
	Hub   *Hub
	// Logger records what the heartbeat says of the pack. Nil discards it.
	Logger *slog.Logger
	// Surface says the y of the highest block at a block of a dimension,
	// by the dimension's name, or false where it is not known. It is read
	// once for each entity of each sample, not for each frame sent, and
	// must be set before the first record is ingested. Nil leaves every
	// entity without one.
	Surface func(dimension string, x, z int32) (int32, bool)
	// Counters takes the pack's counts records. Nil refuses them, which is
	// how a map that is not keeping counters stays one.
	Counters *Counters
	// Roster is told of each player in each sample, which is how the map
	// remembers who has played once they are offline. Nil tells nobody.
	Roster interface {
		Seen(id, name string, at time.Time)
	}

	flush sync.Mutex

	mu              sync.Mutex
	heartbeat       time.Time
	interval        float64
	ready           bool
	players         map[string]struct{}
	gen             int64
	haveGen         bool
	completeGen     int64
	haveCompleteGen bool
	sample          map[string]*playerDimension
	playerJoin      time.Time
}

type playerDimension struct {
	parts [][]Entity
	have  []bool
}

// New builds a Layer that draws nothing older than ttl and at most max
// entities of each kind per dimension.
func New(ttl time.Duration, max int, logger *slog.Logger) *Layer {
	return &Layer{Store: &Store{TTL: ttl, Max: max}, Hub: &Hub{}, Logger: logger}
}

// RawRecord is a record as the bridge hands it over.
type RawRecord struct {
	// ID orders records within one run of the bridge and restarts with it.
	ID int64
	// At is when the bridge received the line.
	At time.Time
	// Data is the record's JSON. The bridge has already removed the
	// sentinel; a whole console line is read too.
	Data string
}

// Ingest takes one record from the bridge, read at now.
func (l *Layer) Ingest(raw RawRecord, now time.Time) {
	rec, stripped, err := Parse(raw.Data)
	if stripped {
		metricFrames.WithLabelValues(resultNulStripped).Inc()
	}
	if err != nil {
		metricFrames.WithLabelValues(resultUnparseable).Inc()
		return
	}
	at := raw.At
	// The bridge's clock is trusted for age, but not to be ahead of this
	// one: a record from the future would outlive its welcome by the skew.
	if at.IsZero() || at.After(now) {
		at = now
	}
	l.mu.Lock()
	if rec.Kind == Players {
		l.notePlayers(rec, at)
	}
	if rec.Kind == Tick {
		l.beat(rec, at)
	}
	l.mu.Unlock()

	if rec.Kind == Counts {
		result := resultDropped
		if l.Counters != nil {
			result = l.Counters.Apply(rec, at)
		}
		metricFrames.WithLabelValues(result).Inc()
		return
	}

	l.annotate(&rec)
	if rec.Kind == Players && l.Roster != nil {
		for _, p := range rec.Items {
			l.Roster.Seen(p.ID, p.Name, at)
		}
	}

	metricFrames.WithLabelValues(l.Store.Apply(rec, at)).Inc()
	metricLastFrame.Set(float64(at.UnixMilli()) / 1000)
	metricIngestLag.Observe(now.Sub(at).Seconds())
	if rec.SentMillis > 0 {
		metricLogLag.Observe(max(0, at.Sub(time.UnixMilli(rec.SentMillis)).Seconds()))
	}
}

func (l *Layer) notePlayers(rec Record, at time.Time) {
	if l.haveGen && rec.Gen < l.gen {
		l.players = nil
		l.sample = nil
		l.haveCompleteGen = false
	} else if l.haveGen && rec.Gen == l.gen && l.haveCompleteGen && rec.Gen <= l.completeGen {
		return
	}
	if !l.haveGen || rec.Gen != l.gen {
		l.gen, l.haveGen = rec.Gen, true
		l.sample = make(map[string]*playerDimension, len(render.Dimensions))
	}
	part := l.sample[rec.Dimension]
	if part == nil || len(part.parts) != rec.Parts {
		part = &playerDimension{parts: make([][]Entity, rec.Parts), have: make([]bool, rec.Parts)}
		l.sample[rec.Dimension] = part
	}
	if part.have[rec.Part] {
		return
	}
	part.parts[rec.Part] = rec.Items
	part.have[rec.Part] = true
	if !l.completePlayerSample() {
		return
	}
	current := make(map[string]struct{})
	for _, dimension := range render.Dimensions {
		for _, items := range l.sample[dimension].parts {
			for _, player := range items {
				current[player.ID] = struct{}{}
			}
		}
	}
	for id := range current {
		if _, wasPresent := l.players[id]; !wasPresent {
			l.playerJoin = at
		}
	}
	l.players = current
	l.ready = true
	l.completeGen, l.haveCompleteGen = rec.Gen, true
	l.sample = nil
}

func (l *Layer) completePlayerSample() bool {
	if l.sample == nil {
		return false
	}
	for _, dimension := range render.Dimensions {
		part := l.sample[dimension]
		if part == nil {
			return false
		}
		for _, have := range part.have {
			if !have {
				return false
			}
		}
	}
	return true
}

// Ready reports whether the live feed has delivered a complete player sample.
func (l *Layer) Ready() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ready
}

// LastPlayerJoin is when a player first appeared in a live sample after
// being absent from the previous sample.
func (l *Layer) LastPlayerJoin() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.playerJoin
}

// annotate gives each entity of a record the surface under it. They share
// one backing array, so a sample of a thousand is one allocation.
func (l *Layer) annotate(rec *Record) {
	if l.Surface == nil || len(rec.Items) == 0 {
		return
	}
	surfaces := make([]int32, len(rec.Items))
	for i := range rec.Items {
		it := &rec.Items[i]
		if math.Abs(it.X) > maxBlock || math.Abs(it.Z) > maxBlock {
			continue
		}
		if y, ok := l.Surface(rec.Dimension, int32(math.Floor(it.X)), int32(math.Floor(it.Z))); ok {
			surfaces[i] = y
			it.Surface = &surfaces[i]
		}
	}
}

// beat publishes what the pack says of itself. A changed interval is the
// pack slowing down, or recovering, to protect the server's tick rate, and
// is the one thing here worth a log line.
func (l *Layer) beat(rec Record, at time.Time) {
	if !l.heartbeat.IsZero() {
		metricFrameInterval.Observe(at.Sub(l.heartbeat).Seconds())
	}
	l.heartbeat = at
	metricPackScan.Set(rec.ScanMillis / 1000)
	metricPackInterval.Set(rec.IntervalMillis / 1000)
	if rec.IntervalMillis != l.interval && l.interval != 0 && l.Logger != nil {
		l.Logger.Warn("live pack changed its sampling interval", "was_ms", l.interval, "now_ms", rec.IntervalMillis, "scan_ms", rec.ScanMillis)
	}
	l.interval = rec.IntervalMillis
}

// Flush sends a frame to the browsers watching each dimension that has
// changed since the last call, including one that has just gone stale.
func (l *Layer) Flush(now time.Time) {
	// Records arriving and lists going stale are noticed on different
	// goroutines. Without this, one could read the store first and publish
	// last, leaving browsers on the older frame until the next sample.
	l.flush.Lock()
	defer l.flush.Unlock()
	for dimension, f := range l.Store.Changed(now) {
		l.Hub.Publish(dimension, l.message(f, now))
	}
}

// Current is the frame a browser gets on connecting, so it does not wait
// for the next sample to draw anything.
func (l *Layer) Current(dimension string, now time.Time) Message {
	return l.message(l.Store.Snapshot(dimension, now), now)
}

// Subscribe starts delivering a dimension's frames; false means the hub is
// full.
func (l *Layer) Subscribe(dimension string) (*Subscription, bool) {
	return l.Hub.Subscribe(dimension)
}

type frameJSON struct {
	At *time.Time `json:"at,omitempty"`
	// ServerNow lets the page correct its own clock before it works out how
	// old a frame is.
	ServerNow   time.Time `json:"serverNow"`
	Players     []Entity  `json:"players"`
	Mobs        []Entity  `json:"mobs"`
	More        int       `json:"more"`
	MorePlayers int       `json:"morePlayers,omitempty"`
	Stale       bool      `json:"stale"`
	// TTLSeconds is how long the page may go on drawing this frame if no
	// other arrives.
	TTLSeconds float64 `json:"ttlSeconds"`
}

func (l *Layer) message(f Frame, now time.Time) Message {
	out := frameJSON{ServerNow: now.UTC().Truncate(time.Millisecond), Players: f.Players, Mobs: f.Mobs,
		More: f.More, MorePlayers: f.MorePlayers, Stale: f.Stale, TTLSeconds: l.Store.TTL.Seconds()}
	if !f.At.IsZero() {
		at := f.At.UTC().Truncate(time.Millisecond)
		out.At = &at
	}
	// A list with nothing in it is still a list to the page.
	if out.Players == nil {
		out.Players = []Entity{}
	}
	if out.Mobs == nil {
		out.Mobs = []Entity{}
	}
	data, _ := json.Marshal(out)
	return Message{Data: data, Ready: time.Now()}
}
