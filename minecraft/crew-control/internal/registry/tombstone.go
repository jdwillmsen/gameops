package registry

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

// UndoWindow is how long after a unit is retired that declaring the same id
// under the same name still undoes it. Nothing can drain a unit yet, so a
// unit dropped by mistake is retired like any other, and without this a
// rollback would be refused.
const UndoWindow = 24 * time.Hour

// History is what a unit's latest lifecycle change says about it.
type History struct {
	Unit, Name string
	Retired    bool
	At         time.Time
}

// Record notes a unit's latest lifecycle change. It takes no lock a reload
// holds, so it may be called from inside the lifecycle's own lock.
func (r *Registry) Record(h History) {
	r.histMu.Lock()
	defer r.histMu.Unlock()
	if r.history == nil {
		r.history = map[string]History{}
	}
	r.history[h.Unit] = h
}

// Restore takes the stored history, once it can be read, drops from the
// declaration in force the units it refuses, and holds a declaration that has
// lost more than MaxDrop units: all it lists are served, but as incomplete, so
// that nobody is retired and no unit's work is failed. Until then every declared
// unit is served, so that a database that is away holds no unit back.
func (r *Registry) Restore(all []History) {
	for _, h := range all {
		r.Record(h)
	}
	defer r.checkedOnce.Do(func() { close(r.checked) })
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.snap.Load()
	// A declaration that is not complete retires nobody as it is.
	var gone []string
	if cur.Complete {
		gone = r.leaving(cur, nil)
	}
	// From here the history says what has not yet retired.
	r.served = nil
	if len(all) == 0 && cur.Complete {
		r.log.Warn("registry_unchecked", logging.Fields{"units": len(cur.Roster.Units()),
			"effect": "no unit history is stored, so the declaration is taken as it is"})
	}
	next, refused := r.screen(cur, nil)
	// History that refuses every unit is far likelier to be wrong than a
	// declaration made wholly of retired ones.
	switch {
	case len(refused) == 0:
	case len(next.Roster.Units()) == 0:
		for _, f := range refused {
			r.overruled = append(r.overruled, f.unit)
		}
		r.refuseUnits(refused, "every declared unit is refused, so all are kept")
		next = cur
	default:
		r.refuseUnits(refused, "each refused unit is left out, or keeps the name it had; the rest of the declaration is in force")
	}
	if len(gone) > MaxDrop {
		held := *next
		held.Complete = false
		next = &held
		r.refuseDrop(gone, "no unit is retired and no unit's work is failed until the declaration lists them again")
	}
	if next == cur {
		return
	}
	r.adopt(next)
	for _, fn := range r.onChange {
		fn(next)
	}
}

// HistoryRead is closed once Restore has run. Until then nothing has checked
// the declaration against what was at work before this start.
func (r *Registry) HistoryRead() <-chan struct{} { return r.checked }

type refusal struct{ unit, why string }

// screen is snap without the units history refuses. A unit already in serving
// under the same name is never put out by it, so a record gone wrong cannot
// stop a unit that is at work; one renamed to a name it may not have keeps the
// name it has, which at start is the one history has for it.
func (r *Registry) screen(snap, serving *Snapshot) (*Snapshot, []refusal) {
	r.histMu.Lock()
	defer r.histMu.Unlock()
	if len(r.history) == 0 {
		return snap, nil
	}
	now := r.clock()
	var kept []roster.Unit
	var refused []refusal
	for _, u := range snap.Roster.Units() {
		var old roster.Unit
		var was bool
		if serving != nil {
			old, was = serving.Roster.Get(u.ID)
		}
		if was && strings.EqualFold(old.Name, u.Name) {
			kept = append(kept, u)
			continue
		}
		why := r.why(u, now)
		if why == "" {
			kept = append(kept, u)
			continue
		}
		refused = append(refused, refusal{u.ID, why})
		// Leaving out a unit that was only renamed would retire it.
		name := old.Name
		if own, ok := r.history[u.ID]; !was && ok && !own.Retired {
			name = own.Name
		}
		if name != "" {
			u.Name = name
			kept = append(kept, u)
		}
	}
	if len(refused) == 0 {
		return snap, nil
	}
	rs, err := roster.New(kept)
	if err != nil {
		// Unreachable: these are a subset of a roster already accepted.
		return snap, nil
	}
	next := *snap
	next.Roster = rs
	return &next, refused
}

// why says what refuses u, or nothing. The caller holds histMu.
func (r *Registry) why(u roster.Unit, now time.Time) string {
	own, known := r.history[u.ID]
	switch {
	case known && own.Retired:
		// A clock that has stepped back reads as no time passed, which
		// accepts.
		if now.Sub(own.At) >= UndoWindow {
			return fmt.Sprintf("unit %s was retired at %s and can no longer be declared: remove it, and give a replacement a new id and name",
				u.ID, own.At.UTC().Format(time.RFC3339))
		}
		if own.Name != "" && !strings.EqualFold(own.Name, u.Name) {
			return fmt.Sprintf("unit %s was retired as %q: declare it under that name by %s to undo, or use a new id",
				u.ID, own.Name, own.At.Add(UndoWindow).UTC().Format(time.RFC3339))
		}
		return ""
	// It has been at work under this name, whoever had it before.
	case known && strings.EqualFold(own.Name, u.Name):
		return ""
	}
	for _, id := range slices.Sorted(maps.Keys(r.history)) {
		if h := r.history[id]; id != u.ID && h.Retired && strings.EqualFold(h.Name, u.Name) {
			return fmt.Sprintf("unit %s: the name %q belongs to retired unit %s: give it another name", u.ID, u.Name, id)
		}
	}
	return ""
}

func (r *Registry) refuseUnits(refused []refusal, effect string) {
	var ids []string
	var errs []error
	for _, f := range refused {
		ids = append(ids, f.unit)
		errs = append(errs, errors.New(f.why))
	}
	r.refuseWith(errors.Join(errs...), logging.Fields{"units": ids, "effect": effect})
}

func (r *Registry) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}
