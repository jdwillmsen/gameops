// Package registry holds the declared worlds and units, and re-reads the
// declaration while the service runs.
package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

const (
	// ReloadEvery is how often the file is read again. A mounted ConfigMap
	// changes by swapping a symlink, which reading the path follows.
	ReloadEvery = 5 * time.Second
	maxFileLen  = 256 << 10
	// implicitWorldName is the display name of the world CREW_UNITS implies.
	implicitWorldName = "Crew lab"
)

// Registry is the current declaration. It is a roster.View, so every reader
// sees a reload on its next request or tick.
type Registry struct {
	path string
	log  *logging.Logger
	snap atomic.Pointer[Snapshot]

	// mu serialises reloads and guards everything below.
	mu       sync.Mutex
	onChange []func(*Snapshot)
	// overruled are the units served although history refuses them, for
	// which the declaration stays reported as invalid.
	overruled []string
	// bad is the fault last reported, so a file left broken is logged once.
	bad string
	// seen is the revision read last time and not yet adopted. A change
	// counts only when two reads agree, because a file cut at a unit
	// boundary parses and would drop the units after the cut.
	seen  string
	valid atomic.Bool

	// served is the world of every unit served since start, until the history
	// is read: nothing retires before then, so each change adds to the last.
	// Empty where the world was only implied.
	served map[string]string

	// moved is when each unit last changed world.
	moved map[string]time.Time

	// checked is closed once the stored history has been applied.
	checked     chan struct{}
	checkedOnce sync.Once

	// histMu guards history, apart from mu so that Record never waits on a
	// reload.
	histMu  sync.Mutex
	history map[string]History
	// now is the clock the undo window is read by, set only by tests.
	now func() time.Time
}

// Open reads the registry file at path. With no path, or a file that is
// refused at start, the CREW_UNITS value stands in, so that a bad declaration
// cannot take the console down while the older setting is still rendered.
func Open(path, units string, log *logging.Logger) (*Registry, error) {
	r := &Registry{path: path, log: log, checked: make(chan struct{}), served: map[string]string{}, moved: map[string]time.Time{}}
	r.valid.Store(true)
	var fileErr error
	if path != "" {
		snap, err := read(path)
		if err == nil {
			r.adopt(snap)
			return r, nil
		}
		fileErr = err
	}
	if path != "" && units == "" {
		return nil, fileErr
	}
	snap, err := fromUnits(units)
	if err != nil {
		return nil, errors.Join(fileErr, err)
	}
	if fileErr != nil {
		r.refuse(fileErr, "CREW_UNITS is in use")
	}
	r.adopt(snap)
	return r, nil
}

// fromUnits is the declaration CREW_UNITS implies: the worlds its units name,
// which is the one lab unless it says otherwise.
func fromUnits(units string) (*Snapshot, error) {
	rs, err := roster.Parse(units)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Roster: rs, Rev: rev([]byte(units)), impliedWorld: true}
	for _, u := range rs.Units() {
		if marksFWB(u.URL.Host) {
			return nil, fmt.Errorf("unit %s: a url on the fwb world is not allowed", u.ID)
		}
	}
	for _, id := range rs.Worlds() {
		if marksFWB(id) {
			return nil, errors.New("a world named for fwb is not allowed")
		}
		name := id
		if id == roster.DefaultWorld {
			name = implicitWorldName
		}
		snap.Worlds = append(snap.Worlds, World{ID: id, Name: name, Kind: KindLab, Visibility: VisibilityPublic})
	}
	return snap, nil
}

func read(path string) (*Snapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("registry cannot be read: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFileLen+1))
	if err != nil {
		return nil, fmt.Errorf("registry cannot be read: %w", err)
	}
	if len(raw) > maxFileLen {
		return nil, fmt.Errorf("registry is over %d bytes", maxFileLen)
	}
	return Parse(raw)
}

func rev(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

// Snapshot is the declaration in force.
func (r *Registry) Snapshot() *Snapshot { return r.snap.Load() }

// Valid reports whether the last read of the file was accepted.
func (r *Registry) Valid() bool { return r.valid.Load() }

// OnChange calls fn after each declaration that replaces another.
func (r *Registry) OnChange(fn func(*Snapshot)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onChange = append(r.onChange, fn)
}

// Reload reads the file again, and adopts a change once two reads in a row
// have returned it.
func (r *Registry) Reload() {
	if r.path == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	snap, err := read(r.path)
	if err != nil {
		r.seen = ""
		r.refuse(err, "the last good declaration stays in force")
		return
	}
	cur := r.snap.Load()
	// Counted on what the file declares, before history takes any unit out of it.
	if gone := r.leaving(snap, cur); len(gone) > MaxDrop {
		r.seen = ""
		r.refuseDrop(gone, "the last good declaration stays in force")
		return
	}
	snap, refused := r.screen(snap, cur)
	switch {
	case len(refused) == 0:
		// A unit kept against its history reads as accepted from here on.
		if !slices.ContainsFunc(r.overruled, snap.Roster.Has) {
			r.overruled = nil
			r.bad = ""
			r.valid.Store(true)
		}
	case len(snap.Roster.Units()) == 0:
		r.seen = ""
		r.refuseUnits(refused, "every declared unit is refused; the last good declaration stays in force")
		return
	default:
		r.refuseUnits(refused, "each refused unit is left out, or keeps the name it had; the rest of the declaration is in force")
	}
	// A declaration held at start has the file's content but retires nobody.
	if snap.Rev == cur.Rev && snap.Complete == cur.Complete {
		r.seen = ""
		return
	}
	if snap.Rev != r.seen {
		r.seen = snap.Rev
		return
	}
	r.seen = ""
	r.adopt(snap)
	for _, fn := range r.onChange {
		fn(snap)
	}
}

func (r *Registry) refuse(err error, effect string) {
	r.refuseWith(err, logging.Fields{"effect": effect})
}

// refuseWith logs a fault once for as long as it lasts.
func (r *Registry) refuseWith(err error, fields logging.Fields) {
	r.valid.Store(false)
	if msg := err.Error(); msg != r.bad {
		r.bad = msg
		fields["error"] = msg
		r.log.Error("registry_invalid", fields)
	}
}

func (r *Registry) adopt(snap *Snapshot) {
	if cur := r.snap.Load(); cur != nil && !cur.impliedWorld {
		for _, u := range snap.Roster.Units() {
			if old, ok := cur.Roster.Get(u.ID); ok && old.World != u.World {
				r.moved[u.ID] = r.clock()
			}
		}
	}
	r.snap.Store(snap)
	if r.served != nil {
		for _, u := range snap.Roster.Units() {
			if _, ok := r.served[u.ID]; !ok {
				r.served[u.ID] = worldOf(snap, u)
			}
		}
	}
	r.log.Info("registry_loaded", logging.Fields{"rev": snap.Rev, "worlds": len(snap.Worlds), "units": len(snap.Roster.Units())})
	for _, w := range snap.Worlds {
		if w.Visibility == VisibilityOperators || len(w.Operators) > 0 {
			// Said aloud because the declaration reads as a restriction.
			r.log.Warn("registry_access_not_enforced", logging.Fields{"world": w.ID,
				"effect": "visibility hides the world from /v1/worlds only; operators is not checked"})
		}
	}
}

// Run reloads until ctx ends. With no file there is nothing to reload.
func (r *Registry) Run(ctx context.Context, every time.Duration) {
	if r.path == "" {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.Reload()
		}
	}
}

func (r *Registry) Units() []roster.Unit              { return r.Snapshot().Roster.Units() }
func (r *Registry) Has(id string) bool                { return r.Snapshot().Roster.Has(id) }
func (r *Registry) Get(id string) (roster.Unit, bool) { return r.Snapshot().Roster.Get(id) }
func (r *Registry) NameOf(id string) (string, bool)   { return r.Snapshot().Roster.NameOf(id) }
func (r *Registry) Resolve(key string) (roster.Unit, bool) {
	return r.Snapshot().Roster.Resolve(key)
}
func (r *Registry) Worlds() []string { return r.Snapshot().Roster.Worlds() }
