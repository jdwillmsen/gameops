package lifecycle

import (
	"errors"
	"slices"
	"time"
)

// Phase is what a unit says it is doing about coming into service.
type Phase string

const (
	PhaseJoining Phase = "joining"
	PhaseKitting Phase = "kitting"
	PhaseReady   Phase = "ready"
	PhaseParked  Phase = "parked"
)

// Valid reports a phase a unit may claim.
func (p Phase) Valid() bool {
	return slices.Contains([]Phase{PhaseJoining, PhaseKitting, PhaseReady, PhaseParked}, p)
}

// Facts is what a unit says of the build and server it is running against.
type Facts struct {
	CrewVersion   string   `json:"crew_version,omitempty"`
	Build         string   `json:"build,omitempty"`
	KitRev        string   `json:"kit_rev,omitempty"`
	ServerVersion string   `json:"server_version,omitempty"`
	Protocol      int      `json:"protocol,omitempty"`
	PlayerID      string   `json:"player_id,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
}

var (
	// ErrNotReady is a report that arrived before the tracker could take it.
	ErrNotReady = errors.New("lifecycle not ready")
	// ErrNoHello is a report for a session no hello has been accepted for.
	ErrNoHello = errors.New("no hello for this session")
)

// record is the unit's record once reports about it can be taken.
func (t *Tracker) record(id string) (*Record, error) {
	r, ok := t.recs[id]
	if !t.started || !ok || r.State == Retired {
		return nil, ErrNotReady
	}
	return r, nil
}

// Hello registers a unit's session. From then on the unit is believed about
// its own phase and is never inferred from the poll.
func (t *Tracker) Hello(id, session string, phase Phase, degraded string, facts Facts, now time.Time) (State, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return none, err
	}
	r.Hello = true
	r.heard(now)
	t.newSession(r, session, now)
	r.facts = &facts
	t.apply(r, phase, degraded, now)
	return r.State, nil
}

// Phase takes a unit's report of where it has got to in the session its hello
// named.
func (t *Tracker) Phase(id, session string, phase Phase, degraded string, now time.Time) (State, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return none, err
	}
	if !r.Hello || session != r.SessionID {
		return r.State, ErrNoHello
	}
	r.heard(now)
	t.apply(r, phase, degraded, now)
	return r.State, nil
}

// Beat is the heartbeat a unit puts on its work poll. A poll carrying neither
// session nor phase is from a build that does not report, so a unit rolled
// back to one is inferred from the status poll again.
func (t *Tracker) Beat(id, session string, phase Phase, degraded string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.record(id)
	if err != nil {
		return
	}
	if session == "" && phase == "" {
		r.Hello, r.phase, r.facts, r.Degraded = false, "", nil, ""
		return
	}
	if !r.Hello {
		return
	}
	r.heard(now)
	t.newSession(r, session, now)
	if phase.Valid() {
		t.apply(r, phase, degraded, now)
	}
}

func (r *Record) heard(now time.Time) { r.beatAt, r.seenAt, r.reached = now, now, true }

// newSession takes a unit's new connection to its server, which has to earn
// its way into service again.
func (t *Tracker) newSession(r *Record, session string, now time.Time) {
	if session == "" || session == r.SessionID || session == r.prevSession {
		return
	}
	reconnected := r.SessionID != ""
	r.prevSession, r.SessionID, r.facts = r.SessionID, session, nil
	if reconnected && (r.State.InService() || r.State == Kitting) {
		t.move(r, Joining, ReasonSessionLost, now)
	}
}

// apply moves a unit towards the phase it reports, through every state on the
// way, and writes nothing when it is already there. degraded is what a unit
// reporting ready says it is working without; only such a report changes it,
// so it lasts through the reconnects in between.
func (t *Tracker) apply(r *Record, phase Phase, degraded string, now time.Time) {
	switch r.State {
	case Offboarding:
		// Only a unit that was told to leave is believed to have left.
		if phase == PhaseParked && !r.Parked && r.drain != nil && r.drain.emptied() {
			r.Parked = true
			t.save(r, now)
		}
		return
	case Retired, Draining:
		return
	}
	r.phase = phase
	if phase == PhaseReady {
		r.Degraded = degraded
	}
	if r.State == Failed {
		// Only an operator ends this one.
		if r.Reason == ReasonReturnIncomplete {
			return
		}
		// A unit that was only lost is back by being heard, parked or not. One
		// that failed to join or kit is believed once it says it has managed it.
		if limited(r.Reason) && phase != PhaseReady {
			return
		}
		t.move(r, Provisioning, ReasonRetry, now)
	}
	if phase == PhaseParked {
		return
	}
	// A unit with no history is otherwise left for the poll to adopt as ready,
	// which one that says it is not must not be.
	if r.State == none && phase != PhaseReady {
		t.move(r, Requested, ReasonDeclared, now)
	}
	if r.State == Requested {
		t.move(r, Provisioning, "", now)
	}
	switch phase {
	case PhaseJoining:
		switch {
		case r.State.InService() || r.State == Kitting:
			t.move(r, Joining, ReasonSessionLost, now)
		case r.State == Provisioning:
			t.move(r, Joining, "", now)
		}
	case PhaseKitting:
		if r.State == Provisioning {
			t.move(r, Joining, "", now)
		}
		if r.State == Joining {
			t.move(r, Kitting, "", now)
		}
	case PhaseReady:
		if !r.State.InService() {
			t.move(r, Ready, r.Degraded, now)
		}
	}
}
