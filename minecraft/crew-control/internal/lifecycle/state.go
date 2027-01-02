// Package lifecycle tracks where each declared unit is between being asked
// for and being retired. It is the only writer of that record: units report,
// the declaration asks, and this package decides.
package lifecycle

import "slices"

type State string

const (
	Requested    State = "requested"
	Provisioning State = "provisioning"
	Joining      State = "joining"
	Kitting      State = "kitting"
	Ready        State = "ready"
	Working      State = "working"
	Draining     State = "draining"
	Offboarding  State = "offboarding"
	Retired      State = "retired"
	Failed       State = "failed"
)

// Stopped is how a unit the declaration has not running reads to a viewer. It
// is not a step: nothing moves into it and no history records it.
const Stopped State = "stopped"

// none is a unit nothing has been recorded about.
const none State = ""

// States is every state, in the order a unit passes through them.
var States = []State{Requested, Provisioning, Joining, Kitting, Ready, Working, Draining, Offboarding, Retired, Failed}

// transitions is every move allowed. Anything else is refused.
var transitions = map[State][]State{
	// Straight to ready adopts a unit already at work when tracking begins.
	none:      {Requested, Ready},
	Requested: {Provisioning, Failed, Retired, Draining},
	// Ready from here and from joining is for a unit that never says hello,
	// whose presence in the world is all there is to go on.
	Provisioning: {Joining, Ready, Failed, Draining},
	Joining:      {Kitting, Ready, Failed, Draining},
	Kitting:      {Ready, Joining, Failed, Draining},
	Ready:        {Working, Joining, Draining, Failed},
	Working:      {Ready, Joining, Draining, Failed},
	Draining:     {Ready, Provisioning, Offboarding, Failed},
	Offboarding:  {Provisioning, Retired, Failed},
	// A retry restarts the step that failed.
	Failed:  {Provisioning, Joining, Kitting, Draining, Offboarding, Retired},
	Retired: nil,
}

// Allowed reports whether a unit may move from one state to another.
func Allowed(from, to State) bool { return slices.Contains(transitions[from], to) }

// InService is the states a unit takes work in.
func (s State) InService() bool { return s == Ready || s == Working }

// The closed reasons a transition carries.
const (
	ReasonDeclared       = "declared"
	ReasonPodUnreachable = "pod_unreachable"
	ReasonJoinFailed     = "join_failed"
	ReasonSpawnTimeout   = "spawn_timeout"
	ReasonKitTimeout     = "kit_visit_timeout"
	ReasonHeartbeatLost  = "heartbeat_lost"
	ReasonSessionLost    = "session_lost"
	ReasonRetired        = "retired"
	ReasonRetry          = "retry"
)
