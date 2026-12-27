package events

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

// fallbackCap bounds the memory held while the database is away. It is a
// little under an hour of a busy fleet after short hauls are rolled up; an
// outage longer than that loses its oldest events, which the log says.
const fallbackCap = 20000

// The server runs in 128Mi, so what is held is bounded in bytes as well, and
// is written back a piece at a time.
const (
	fallbackBytes    = 16 << 20
	replayChunk      = 500
	replayChunkBytes = 1 << 20
	// This many calls that stored nothing, and the failing piece is tried one
	// event at a time.
	replayStrikes = 3
)

// replayBudget is how long one append spends writing held events back, so
// whoever is posting is not kept waiting for the whole backlog.
var replayBudget = 2 * time.Second

var errBacklog = errors.New("events: held events are still being written back")

// Fallback keeps the console's history working when the database is not: a
// store that is unset, unreachable or missing its table is replaced by a
// bounded in-memory one, loudly, and its contents are written back once the
// database answers again.
//
// Reads during an outage see only what memory holds, so history looks shorter
// than it is rather than the console going dark.
type Fallback struct {
	log *logging.Logger
	mem *Memory

	// mu orders appends so replay cannot interleave with a live batch.
	mu sync.Mutex
	// strikes counts calls that wrote nothing back; singles is how many held
	// events are still to be tried alone. Both are under mu.
	strikes, singles int
	primary          atomic.Pointer[Store]
	// seen is the newest id the database is known to have stored, which is
	// where a live reader joining during an outage starts from.
	seen atomic.Int64

	degraded atomic.Bool
	diverted atomic.Int64
	replayed atomic.Int64
	lost     atomic.Int64
}

var _ Store = (*Fallback)(nil)

func NewFallback(log *logging.Logger) *Fallback {
	f := &Fallback{log: log, mem: NewMemory()}
	// Offset by the start time so a restart during an outage does not hand out
	// ids a browser already holds.
	f.mem.nextID = heldBase + time.Now().Unix()<<20
	f.degraded.Store(true)
	log.Error("event_store_degraded", logging.Fields{
		"error":  ErrNoPrimary.Error(),
		"effect": "events are held in memory only and are lost on restart until the database is reached",
	})
	return f
}

// SetPrimary installs the database store. Until then, and whenever it fails,
// the memory store serves.
func (f *Fallback) SetPrimary(s Store) { f.primary.Store(&s) }

// Degraded reports whether the last write went to memory instead of the
// database. It starts true: before the database is first reached, memory is
// what serves.
func (f *Fallback) Degraded() bool { return f.degraded.Load() }

// Diverted counts events written to memory instead of the database.
func (f *Fallback) Diverted() int64 { return f.diverted.Load() }

// Replayed counts diverted events written back to the database afterwards.
func (f *Fallback) Replayed() int64 { return f.replayed.Load() }

// Lost counts diverted events that fell off the bounded memory before the
// database came back.
func (f *Fallback) Lost() int64 { return f.lost.Load() }

func (f *Fallback) note(id int64) {
	for {
		old := f.seen.Load()
		if id <= old || f.seen.CompareAndSwap(old, id) {
			return
		}
	}
}

func (f *Fallback) store() Store {
	if p := f.primary.Load(); p != nil {
		return *p
	}
	return nil
}

// ErrNoPrimary is why a write went to memory before the database was ever
// reached.
var ErrNoPrimary = errors.New("events: database store not connected")

func (f *Fallback) Append(ctx context.Context, ev []Event) error {
	if len(ev) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.store()
	err := ErrNoPrimary
	if p != nil {
		// What is held goes first, and ev waits behind whatever is left.
		if err = f.replay(ctx, p); err == nil {
			if err = p.Append(ctx, ev); err == nil {
				f.recovered(ctx, p)
				return nil
			}
		}
	}
	// Once per outage: the metric carries the running count.
	if !f.degraded.Swap(true) {
		f.log.Error("event_store_degraded", logging.Fields{
			"error":  err.Error(),
			"effect": "events are held in memory only and are lost on restart",
			"events": len(ev),
		})
	}
	f.divert(ctx, ev)
	return nil
}

// recovered notes that everything has reached the database.
func (f *Fallback) recovered(ctx context.Context, p Store) {
	// Read now, while the database answers: it cannot be asked once it has
	// stopped.
	if r, ok := p.(IDReader); ok {
		if id, err := r.LastID(ctx); err == nil {
			f.note(id)
		}
	}
	if f.degraded.Swap(false) {
		f.log.Warn("event_store_recovered", logging.Fields{"replayed": f.replayed.Load(), "lost": f.lost.Load()})
	}
}

func (f *Fallback) divert(ctx context.Context, ev []Event) {
	_ = f.mem.Append(ctx, ev)
	f.diverted.Add(int64(len(ev)))
	f.lost.Add(int64(f.mem.trim(fallbackCap, fallbackBytes)))
}

// replay writes what memory holds back to the database, oldest first, a piece
// at a time, and forgets each piece only once it is stored. It returns nil when
// nothing is left.
//
// An event is given up on only when the database calls it bad data, or keeps
// refusing it, takes another and then refuses it once more: a database that
// takes nothing, for whatever reason, costs no events.
func (f *Fallback) replay(ctx context.Context, p Store) error {
	start := time.Now()
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, replayBudget)
	defer cancel()
	wrote := false
	for {
		n := replayChunk
		if f.singles > 0 {
			n = 1
		}
		chunk := f.mem.oldest(n, replayChunkBytes)
		if len(chunk) == 0 {
			f.strikes, f.singles = 0, 0
			return nil
		}
		// A piece started late would be cut off by the budget and look like
		// the database refusing it.
		if wrote && time.Since(start) > replayBudget/2 {
			return errBacklog
		}
		err := f.write(ctx, p, chunk)
		if err == nil {
			wrote = true
			f.singles = max(f.singles-1, 0)
			continue
		}
		if !wrote {
			f.strikes++
		}
		switch {
		case f.singles == 0 && (rejected(err) || f.strikes >= replayStrikes):
			f.singles = len(chunk)
		case f.singles > 0 && rejected(err):
			f.drop(chunk[0], err)
		case f.singles > 0 && f.strikes >= replayStrikes && f.takesAnother(ctx, p):
			// The database may only have come back since the refusal. A budget of
			// its own keeps a slow refusal from looking unfinished for ever.
			again, stop := context.WithTimeout(caller, replayBudget)
			err = f.write(again, p, chunk)
			stop()
			switch {
			case err == nil:
				f.singles = max(f.singles-1, 0)
			case caller.Err() != nil:
				return err
			default:
				f.drop(chunk[0], err)
			}
		default:
			return err
		}
	}
}

// write stores held events and forgets them.
func (f *Fallback) write(ctx context.Context, p Store, held []Event) error {
	// The database assigns its own ids; a memory id would point at nothing
	// there.
	ev := slices.Clone(held)
	for i := range ev {
		ev[i].ID, ev[i].CauseRef = 0, nil
	}
	if err := p.Append(ctx, ev); err != nil {
		return err
	}
	f.mem.remove(held)
	f.replayed.Add(int64(len(held)))
	f.strikes = 0
	return nil
}

// takesAnother reports whether the database stores a later event than the
// first, trying ever further back so a run of bad ones does not look like a
// database that takes nothing.
func (f *Fallback) takesAnother(ctx context.Context, p Store) bool {
	for _, e := range f.mem.further() {
		if f.write(ctx, p, []Event{e}) == nil {
			return true
		}
	}
	return false
}

func (f *Fallback) drop(e Event, err error) {
	f.mem.remove([]Event{e})
	f.lost.Add(1)
	f.strikes, f.singles = 0, max(f.singles-1, 0)
	f.log.Error("event_replay_rejected", logging.Fields{"error": err.Error(), "events": 1, "unit": e.Unit, "kind": e.Kind})
}

func (f *Fallback) Query(ctx context.Context, q Query) (Page, error) {
	if p := f.store(); p != nil {
		page, err := p.Query(ctx, q)
		// Memory holds no worlds, so a world filter has no second answer.
		if err == nil || errors.Is(err, ErrInvalid) || q.World != "" {
			return page, err
		}
		f.log.Warn("event_query_fallback", logging.Fields{"error": err.Error()})
	} else if q.World != "" {
		return Page{}, errors.Join(ErrUnavailable, ErrNoPrimary)
	}
	return f.mem.Query(ctx, q)
}

// QueryPrimary reads the database alone. A reader that acts on history being
// absent must not be answered from memory while the database is away.
func (f *Fallback) QueryPrimary(ctx context.Context, q Query) (Page, error) {
	p := f.store()
	if p == nil {
		return Page{}, ErrNoPrimary
	}
	return p.Query(ctx, q)
}

// Prune applies the same cutoff to both stores, so the memory held during an
// outage cannot outlive the retention window either. The database's report is
// the one returned.
func (f *Fallback) Prune(ctx context.Context, before time.Time, sample int, dryRun bool) (PruneReport, error) {
	memRep, memErr := f.mem.Prune(ctx, before, sample, dryRun)
	p := f.store()
	if p == nil {
		return memRep, memErr
	}
	return p.Prune(ctx, before, sample, dryRun)
}

// errBadRow is a row no database would take, refused before it is sent.
var errBadRow = errors.New("events: row holds a NUL byte")

// rejected reports a data error (class 22 or 23): the database is up and
// refuses the rows themselves, which retrying cannot fix.
func rejected(err error) bool {
	if errors.Is(err, errBadRow) {
		return true
	}
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23"))
}

// size is roughly what an event costs to hold.
func size(e Event) int {
	return 256 + len(e.Unit) + len(e.Kind) + len(e.Payload) + len(e.ReasonCode) + len(e.SessionID) + len(e.CrewVersion)
}

// trim drops the longest held events beyond either bound and reports how many
// went. The slice stays in id order, which oldest and After rely on.
func (m *Memory) trim(count, bytes int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep, total := 0, 0
	for keep < len(m.events) && keep < count {
		total += size(m.events[len(m.events)-1-keep])
		if total > bytes {
			break
		}
		keep++
	}
	over := len(m.events) - keep
	if over == 0 {
		return 0
	}
	m.events = append([]Event(nil), m.events[over:]...)
	return over
}

// oldest copies up to count events, lowest id first, stopping short of bytes
// but never returning none while any are held.
func (m *Memory) oldest(count, bytes int) []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, total := 0, 0
	for n < len(m.events) && n < count {
		if total += size(m.events[n]); total > bytes && n > 0 {
			break
		}
		n++
	}
	return slices.Clone(m.events[:n])
}

// further returns the events one, two, four and so on places behind the
// oldest, and the newest.
func (m *Memory) further() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	last := len(m.events) - 1
	for i := 1; i < last; i *= 2 {
		out = append(out, m.events[i])
	}
	if last > 0 {
		out = append(out, m.events[last])
	}
	return out
}

func (m *Memory) remove(gone []Event) {
	ids := make(map[int64]bool, len(gone))
	for _, e := range gone {
		ids[e.ID] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = slices.DeleteFunc(m.events, func(e Event) bool { return ids[e.ID] })
}
