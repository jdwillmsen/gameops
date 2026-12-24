package lifecycle

import (
	"slices"
	"sync"
	"time"
)

const (
	// LostAfter is how long a unit may go unheard before it has failed.
	LostAfter = 60 * time.Second
	// provisionBudget covers a pod's own startup probe.
	provisionBudget = 5 * time.Minute
	// joinBudget is generous because units join in a stagger this service
	// is not told about.
	joinBudget = 10 * time.Minute
	kitBudget  = 3 * time.Minute
	// legacyGrace is how long a unit must have stood in the world, saying
	// nothing of itself, before it is taken to be ready.
	legacyGrace = 15 * time.Second

	// attemptsMax bounds the retries of a join or kit failure. Losing contact
	// is retried without limit, since the unit comes back on its own.
	attemptsMax = 3
	backoffMin  = 30 * time.Second
	backoffMax  = 10 * time.Minute
)

// Unit is one declared unit.
type Unit struct {
	ID, Name, World, Role, Squad string
}

// Reading is what the last successful poll of a unit said. A unit that did
// not answer has a zero Reading.
type Reading struct {
	Reached, InWorld, Working bool
	SessionID                 string
}

// Change is one transition, which is also all that is stored of a unit: the
// latest one restores it.
type Change struct {
	Unit, Name, World string
	From, To          State
	Reason, SessionID string
	At                time.Time
	// Hello says the unit reports for itself, so it is never inferred.
	Hello bool
	// Parked says an offboarding unit has left the world.
	Parked   bool
	Attempts int
}

// Persisted reports whether the change is worth a history row. A unit moves
// between ready and working with every task, which the task events already
// record.
func (c Change) Persisted() bool { return !(c.From.InService() && c.To.InService()) }

// Record is one unit as it stands.
type Record struct {
	Unit
	State     State
	Reason    string
	SessionID string
	Since     time.Time
	Hello     bool
	Parked    bool

	failedFrom State
	attempts   int
	retryAt    time.Time
	seenAt     time.Time
	worldSince time.Time
	declared   bool
}

// Exhausted reports whether a failed unit will not be retried.
func (r Record) Exhausted() bool {
	return r.State == Failed && limited(r.Reason) && r.attempts >= attemptsMax
}

func limited(reason string) bool { return reason != ReasonHeartbeatLost && reason != ReasonSessionLost }

// Tracker holds every unit's state.
type Tracker struct {
	emit func(Change)

	mu      sync.Mutex
	recs    map[string]*Record
	order   []string
	started bool
}

// New returns a tracker that hands each change to be stored to emit, which
// runs under the tracker's lock and so must neither block nor call back.
func New(emit func(Change)) *Tracker {
	return &Tracker{emit: emit, recs: map[string]*Record{}}
}

// Restore loads each unit's latest stored change and starts the tracker.
// Until then it moves nothing, or every restart would record every unit as
// newly asked for.
func (t *Tracker) Restore(latest []Change, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range latest {
		r := &Record{
			Unit:  Unit{ID: c.Unit, Name: c.Name, World: c.World},
			State: c.To, Reason: c.Reason, SessionID: c.SessionID, Since: c.At,
			Hello: c.Hello, Parked: c.Parked, attempts: c.Attempts, seenAt: now,
		}
		if c.To == Failed {
			r.failedFrom = c.From
		}
		if old, ok := t.recs[c.Unit]; ok {
			r.declared, r.Unit = old.declared, old.Unit
		} else {
			t.order = append(t.order, c.Unit)
		}
		t.recs[c.Unit] = r
	}
	t.started = true
}

// Started reports whether stored history has been loaded.
func (t *Tracker) Started() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started
}

// move is the only way a state changes.
func (t *Tracker) move(r *Record, to State, reason string, now time.Time) bool {
	if !Allowed(r.State, to) {
		return false
	}
	c := Change{Unit: r.ID, Name: r.Name, World: r.World, From: r.State, To: to, Reason: reason,
		SessionID: r.SessionID, At: now, Hello: r.Hello}
	if to == Failed {
		r.failedFrom = r.State
		if limited(reason) {
			r.attempts++
		}
		r.retryAt = now.Add(backoff(r.attempts))
	}
	if to == Ready {
		r.attempts = 0
	}
	if to != Offboarding {
		r.Parked = false
	}
	r.State, r.Reason, r.Since = to, reason, now
	c.Parked, c.Attempts = r.Parked, r.attempts
	if c.Persisted() && t.emit != nil {
		t.emit(c)
	}
	return true
}

func backoff(attempt int) time.Duration {
	d := backoffMin
	for i := 1; i < attempt && d < backoffMax; i++ {
		d *= 2
	}
	return min(d, backoffMax)
}

// Tick moves every declared unit on by what the poll says. complete says the
// declaration lists every unit there is, stopped ones too, so that a unit
// missing from it has been removed and not merely scaled away.
func (t *Tracker) Tick(now time.Time, units []Unit, complete bool, readings map[string]Reading) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		return
	}
	for _, r := range t.recs {
		r.declared = false
	}
	for _, u := range units {
		r, ok := t.recs[u.ID]
		if !ok {
			r = &Record{Unit: u}
			t.recs[u.ID] = r
			t.order = append(t.order, u.ID)
		}
		r.Unit, r.declared = u, true
		if r.State == none {
			t.move(r, Requested, ReasonDeclared, now)
		}
		t.step(r, readings[u.ID], now)
	}
	if !complete {
		return
	}
	for _, id := range t.order {
		r := t.recs[id]
		if !r.declared && (r.State == Requested || r.State == Failed || r.State == Offboarding && r.Parked) {
			t.move(r, Retired, ReasonRetired, now)
		}
	}
}

func (t *Tracker) step(r *Record, in Reading, now time.Time) {
	if in.Reached {
		r.seenAt = now
	}
	if !in.InWorld {
		r.worldSince = time.Time{}
	} else if r.worldSince.IsZero() {
		r.worldSince = now
	}
	if in.SessionID != "" && in.SessionID != r.SessionID {
		reconnected := r.SessionID != ""
		r.SessionID = in.SessionID
		if reconnected && (r.State.InService() || r.State == Kitting) {
			t.move(r, Joining, ReasonSessionLost, now)
		}
	}
	switch r.State {
	case Requested, Failed, Retired, none:
	default:
		if !r.Parked && !r.seenAt.IsZero() && now.Sub(r.seenAt) > LostAfter {
			t.move(r, Failed, ReasonHeartbeatLost, now)
			return
		}
	}
	settled := !r.Hello && !r.worldSince.IsZero() && now.Sub(r.worldSince) >= legacyGrace
	switch r.State {
	case Requested:
		if in.Reached {
			t.move(r, Provisioning, "", now)
		} else if now.Sub(r.Since) > provisionBudget {
			t.move(r, Failed, ReasonPodUnreachable, now)
		}
	case Provisioning, Joining:
		switch {
		case settled:
			t.move(r, Ready, "", now)
		case now.Sub(r.Since) > joinBudget && !in.InWorld:
			reason := ReasonJoinFailed
			if r.State == Joining {
				reason = ReasonSpawnTimeout
			}
			t.move(r, Failed, reason, now)
		}
	case Kitting:
		if now.Sub(r.Since) > kitBudget {
			t.move(r, Failed, ReasonKitTimeout, now)
		}
	case Ready:
		if in.Working {
			t.move(r, Working, "", now)
		}
	case Working:
		if in.Reached && !in.Working {
			t.move(r, Ready, "", now)
		}
	case Failed:
		switch {
		// Seeing the unit at work outweighs any retry budget, or an outage
		// longer than the budget would leave the fleet failed for good.
		case settled, r.Reason == ReasonHeartbeatLost && in.Reached:
			t.move(r, Provisioning, ReasonRetry, now)
		case limited(r.Reason) && r.attempts < attemptsMax && !now.Before(r.retryAt):
			to := r.failedFrom
			if !Allowed(Failed, to) {
				to = Provisioning
			}
			t.move(r, to, ReasonRetry, now)
		}
	}
}

// Get is one unit's record.
func (t *Tracker) Get(id string) (Record, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, ok := t.recs[id]
	if !ok {
		return Record{}, false
	}
	return *r, true
}

// List is the declared units in declaration order of first sight, and the
// retired ones after them when asked.
func (t *Tracker) List(retired bool) []Record {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out, gone []Record
	for _, id := range t.order {
		switch r := t.recs[id]; {
		case r.State == Retired:
			gone = append(gone, *r)
		case r.declared:
			out = append(out, *r)
		}
	}
	if retired {
		out = append(out, gone...)
	}
	return slices.Clip(out)
}
