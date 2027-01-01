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
	// Stopped says the declaration has the unit not running.
	Stopped bool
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
	// Facts is what the unit said of itself for this session, if anything.
	Facts *Facts
	// EverReady says the unit has been in service at some time.
	EverReady bool
	// Degraded is the kit failure a unit went back to work with, if any.
	Degraded string
	// Drain is set while the unit is being taken out of service.
	Drain *Drain
}

// Persisted reports whether the change is worth a history row. A unit moves
// between ready and working with every task, hundreds of times an hour, and the
// task events already record that.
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
	// budgetFrom is when the current step's time began to run. It differs
	// from Since after a restart, which this process must not count against
	// the unit.
	budgetFrom time.Time
	// reached says this process has heard the unit at least once.
	reached  bool
	declared bool
	// stoppedAt is when the declaration stopped the unit, zero while it runs.
	// It is never stored: the declaration says it afresh after a restart, and
	// an older build could not read a stored state it does not know.
	stoppedAt time.Time
	// beatAt is the last heartbeat of a unit that says hello.
	beatAt time.Time
	// phase is the last one the unit reported.
	phase Phase
	// prevSession lets a request sent before a reconnect, and arriving after
	// it, be told from another reconnect.
	prevSession string
	facts       *Facts
	// EverReady says the unit has been in service, so that a failed kit visit
	// need not keep it out again.
	EverReady bool
	Degraded  string
	// drain is replaced or changed only under the tracker's lock; copies of a
	// record must read it through Draining.
	drain *Drain
}

// Draining is the unit's drain request, nil when it has none.
func (r Record) Draining() *Drain { return r.drain.clone() }

func (d *Drain) clone() *Drain {
	if d == nil {
		return nil
	}
	c := *d
	return &c
}

// Held reports a unit to be handed no tasks: one that failed, or one that says
// for itself that it is not yet ready.
func (r Record) Held() bool {
	switch r.State {
	case Failed:
		return true
	case Provisioning, Joining, Kitting:
		return r.Hello
	}
	return false
}

// Exhausted reports whether a failed unit will not be retried.
func (r Record) Exhausted() bool {
	return r.State == Failed && (heldReason(r.Reason) || limited(r.Reason) && r.attempts >= attemptsMax)
}

// retryTo is the state a failed unit is tried again from. One undrained since
// it failed has no drain to go back to.
func (r *Record) retryTo() State {
	to := r.failedFrom
	if r.drain == nil && (to == Draining || to == Offboarding) || !Allowed(Failed, to) {
		return Provisioning
	}
	return to
}

func limited(reason string) bool { return reason != ReasonHeartbeatLost && reason != ReasonSessionLost }

// Tracker holds every unit's state.
type Tracker struct {
	emit func(Change)

	mu      sync.Mutex
	recs    map[string]*Record
	order   []string
	started bool
	ticked  bool
	// adoptUntil bounds the wait, after starting, for a unit with no history
	// to be found already in the world before it is recorded as newly asked
	// for. Without it the first run of this tracker would record a whole
	// working fleet as new.
	adoptUntil time.Time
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
			Hello: c.Hello, Parked: c.Parked, attempts: c.Attempts, seenAt: now, beatAt: now, budgetFrom: now,
			facts: c.Facts, Degraded: c.Degraded, drain: c.Drain.clone(),
			EverReady: c.EverReady || c.From.InService() || c.To.InService(),
		}
		if c.To == Failed {
			r.failedFrom = c.From
			if c.From == Failed && c.Drain != nil {
				r.failedFrom = Draining
				if c.Drain.Offboarding {
					r.failedFrom = Offboarding
				}
			}
		}
		if old, ok := t.recs[c.Unit]; ok {
			if c.World != old.World {
				r.facts = nil
			}
			r.declared, r.Unit = old.declared, old.Unit
		} else {
			t.order = append(t.order, c.Unit)
		}
		t.recs[c.Unit] = r
	}
	t.started = true
	t.adoptUntil = now.Add(provisionBudget)
}

// Started reports whether there is anything to read: history loaded, and the
// declared units seen at least once since.
func (t *Tracker) Started() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ticked
}

// move is the only way a state changes.
func (t *Tracker) move(r *Record, to State, reason string, now time.Time) bool {
	// A unit being taken out of service comes back to that, not to work.
	if r.drain != nil {
		switch to {
		case Provisioning, Joining, Kitting, Ready, Working:
			to = Draining
			if r.drain.Offboarding {
				to = Offboarding
			}
		}
	}
	if !Allowed(r.State, to) {
		return false
	}
	if to.InService() {
		r.EverReady = true
	}
	c := Change{EverReady: r.EverReady, Degraded: r.Degraded, Unit: r.ID, Name: r.Name, World: r.World, From: r.State, To: to, Reason: reason,
		SessionID: r.SessionID, At: now, Hello: r.Hello, Facts: r.facts}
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
	r.State, r.Reason, r.Since, r.budgetFrom = to, reason, now, now
	c.Parked, c.Attempts, c.Drain = r.Parked, r.attempts, r.drain.clone()
	if c.Persisted() && t.emit != nil {
		t.emit(c)
	}
	return true
}

// save stores what changed about a unit that stayed in its state, since the
// latest change is all a restart has.
func (t *Tracker) save(r *Record, now time.Time) {
	if t.emit == nil || r.State == none {
		return
	}
	t.emit(Change{Unit: r.ID, Name: r.Name, World: r.World, From: r.State, To: r.State, Reason: r.Reason,
		SessionID: r.SessionID, At: now, Hello: r.Hello, Facts: r.facts, EverReady: r.EverReady,
		Degraded: r.Degraded, Parked: r.Parked, Attempts: r.attempts, Drain: r.drain.clone()})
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
	t.ticked = true
	// The worlds some unit is standing in, which shows their server is up.
	up := map[string]bool{}
	for _, u := range units {
		if readings[u.ID].InWorld {
			up[u.World] = true
		}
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
		// The declaration is the only way back for a retired unit, so one
		// that lists it again starts it over.
		if r.State == Retired {
			*r = Record{Unit: u}
		}
		// What it said of itself belongs to the world it said it in, which may
		// be hidden from those who can see the new one.
		if r.World != u.World {
			r.facts = nil
		}
		r.Unit, r.declared = u, true
		if u.Stopped {
			if r.stoppedAt.IsZero() {
				t.stop(r, now)
			}
			// Kept fresh so that one removed while stopped goes the usual way.
			r.seenAt, r.beatAt, r.budgetFrom = now, now, now
			continue
		}
		// Only the mark goes: a started unit may have said hello before the
		// declaration that starts it was read.
		r.stoppedAt = time.Time{}
		if r.State == none && !now.Before(t.adoptUntil) {
			t.move(r, Requested, ReasonDeclared, now)
		}
		t.step(r, readings[u.ID], up[u.World], now)
	}
	if !complete {
		return
	}
	for _, id := range t.order {
		r := t.recs[id]
		if r.declared || r.State == Retired {
			continue
		}
		// A removed unit is no longer polled. One that was in service goes
		// silent, fails for it, and retires from there.
		if r.State != Requested && !(r.State == Offboarding && r.Parked) {
			if r.State != Failed && now.Sub(r.seenAt) > LostAfter {
				t.move(r, Failed, ReasonHeartbeatLost, now)
			}
			if r.State != Failed {
				continue
			}
		}
		t.move(r, Retired, ReasonRetired, now)
	}
}

// stop forgets what the unit's last process did, since the next one is a new
// unit's in all but name. One with history is left as asked for, which gives it
// that long to come up and lets it be retired; nothing is recorded.
func (t *Tracker) stop(r *Record, now time.Time) {
	was, drain := *r, r.drain
	*r = Record{Unit: r.Unit, declared: true, stoppedAt: now, drain: drain}
	switch {
	case drain != nil && drain.Offboarding:
		// Scaling a parked unit away is one way of removing it, and must not
		// bring it back to be drained again.
		r.State, r.Reason, r.Since, r.Parked = was.State, was.Reason, was.Since, was.Parked
		r.failedFrom, r.Hello = was.failedFrom, was.Hello
	case was.State != none:
		r.State, r.Since = Requested, now
	}
}

func (t *Tracker) step(r *Record, in Reading, worldUp bool, now time.Time) {
	if in.Reached {
		r.seenAt, r.reached = now, true
	}
	if !in.InWorld {
		r.worldSince = time.Time{}
	} else if r.worldSince.IsZero() {
		r.worldSince = now
	}
	// A unit that says hello names its own session; a poll read before a
	// reconnect would otherwise look like another one.
	if !r.Hello && in.SessionID != "" && in.SessionID != r.SessionID {
		reconnected := r.SessionID != ""
		r.SessionID = in.SessionID
		if reconnected && (r.State.InService() || r.State == Kitting) {
			// A new connection has to stand in the world afresh.
			if !r.worldSince.IsZero() {
				r.worldSince = now
			}
			t.move(r, Joining, ReasonSessionLost, now)
		}
	}
	switch r.State {
	case Requested, Failed, Retired, none:
	default:
		heard := r.seenAt
		if r.Hello {
			heard = r.beatAt
		}
		if !r.Parked && !heard.IsZero() && now.Sub(heard) > LostAfter {
			t.move(r, Failed, ReasonHeartbeatLost, now)
			return
		}
	}
	// The budgets are for a unit that could be getting on. With nobody in its
	// world the server is as likely to be down, and one that says it is parked
	// is out on purpose.
	if r.Hello {
		switch r.State {
		case Provisioning, Joining:
			if !worldUp || r.phase == PhaseParked {
				r.budgetFrom = now
			}
		case Kitting:
			if !in.InWorld || r.phase == PhaseParked {
				r.budgetFrom = now
			}
		}
	}
	settled := !r.Hello && !r.worldSince.IsZero() && now.Sub(r.worldSince) >= legacyGrace
	switch r.State {
	case none:
		if in.InWorld {
			t.move(r, Ready, "", now)
		}
	case Requested:
		if in.Reached {
			t.move(r, Provisioning, "", now)
		} else if now.Sub(r.budgetFrom) > provisionBudget {
			t.move(r, Failed, ReasonPodUnreachable, now)
		}
	case Provisioning, Joining:
		late := now.Sub(r.budgetFrom) > joinBudget && !in.InWorld
		switch {
		case settled:
			t.move(r, Ready, "", now)
		case late && !r.reached:
			t.move(r, Failed, ReasonPodUnreachable, now)
		// Only a unit that reports itself can be said to be failing to join.
		// One that only answers the poll may be out of the world on purpose,
		// parked until it is wanted or waiting out a server that is down.
		case late && r.Hello:
			reason := ReasonJoinFailed
			if r.State == Joining {
				reason = ReasonSpawnTimeout
			}
			t.move(r, Failed, reason, now)
		}
	case Kitting:
		if now.Sub(r.budgetFrom) > kitBudget {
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
		// Only an operator ends these, however well the unit looks.
		case heldReason(r.Reason):
		// Seeing the unit at work outweighs any retry budget, or an outage
		// longer than the budget would leave the fleet failed for good.
		case settled, !r.Hello && in.Reached && (r.Reason == ReasonHeartbeatLost || r.Reason == ReasonPodUnreachable):
			t.move(r, Provisioning, ReasonRetry, now)
		case limited(r.Reason) && r.attempts < attemptsMax && !now.Before(r.retryAt):
			t.move(r, r.retryTo(), ReasonRetry, now)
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
