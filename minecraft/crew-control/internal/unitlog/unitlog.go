// Package unitlog is the narrow view of the stored unit event stream that the
// rule engines read. The rules are pure functions over these values, so the
// same code runs in production and in a replay test, and none of them can see
// a coordinate.
package unitlog

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/dimension"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

// Kinds the rules care about. task_* and died come from the poller today;
// kit_failed and session_error are what units are to emit once the closed
// failure vocabulary exists.
const (
	KindTaskStarted = "task_started"
	KindTaskDone    = "task_done"
	KindTaskFailed  = "task_failed"
	KindDied        = "died"
	KindKitFailed   = "kit_failed"
	KindSession     = "session_error"
	KindLowHunger   = "low_hunger"
	KindLowHealth   = "low_health"
	// KindEffectGained and KindEffectLost carry the closed effect name and
	// the amplifier in the payload, never a duration.
	KindEffectGained = "effect_gained"
	KindEffectLost   = "effect_lost"
	// KindThreatHigh is several hostile mobs close to the unit; the payload
	// has counts only.
	KindThreatHigh = "threat_high"
	// KindFightEnded closes a warrior's run of fighting; the payload has the
	// counts and an outcome from a closed list.
	KindFightEnded = "fight_ended"
	// KindRubberbanding is the server repeatedly overruling a unit's
	// movement; the payload has the correction count and window only.
	KindRubberbanding = "rubberbanding"
	// KindOnline and KindOffline mark a unit's connection coming and going;
	// the rules that need exposure time read them.
	KindOnline  = "online"
	KindOffline = "offline"
	// KindTaskRollup stands for a run of short finished tasks; Count says how
	// many and Duration is their total.
	KindTaskRollup = events.KindTaskRollup
)

// Event carries no position by construction.
type Event struct {
	ID   int64
	Unit string
	At   time.Time
	Kind string
	// Reason is the closed failure code of a failed task.
	Reason string
	// Cause is the id of the event this one names as its cause, or 0.
	Cause    int64
	Template string
	// Task is the id of the task the event is about, when it has one.
	Task string
	// Duration is how long the task ran; zero when unknown.
	Duration time.Duration
	// Count is how many tasks a roll-up stands for, and Last when the latest of
	// them finished, zero on other events.
	Count int
	Last  time.Time
	// Anchor is a coarse, coordinate-free position fingerprint that is equal
	// when a unit has not moved; empty when unknown.
	Anchor string
	// World is the roster slug of the unit's world and Dim the closed name of
	// its dimension, both empty on an event stored before they were recorded.
	World, Dim string
	// LostSession marks a session_error from a unit that had reached the
	// world, as against an attempt to join that failed.
	LostSession bool
}

// joinedStages begin the error of a session that ended after its unit spawned.
// The unit reports no other sign of it, and a stage not listed is not counted.
var joinedStages = []string{"read: ", "start acting: ", "close credits: ", "finish dimension change: ", "request chunk radius"}

const other = "other"

// templates mirrors the units' closed task template list. A name outside it
// is a unit newer than this controller or free text, and reads as "other" so
// it cannot carry a player name, position or token into a public sentence.
var templates = map[string]bool{
	"gather_and_deposit": true, "haul": true, "withdraw": true, "deposit": true, "mine_shaft": true,
	"goto": true, "inspect": true, "observe_blocks": true, "place_block": true, "craft": true,
	"repair_build": true, "build_blueprint": true, "remove_scaffold": true, "come": true, "follow": true, "return_home": true, "use_bed": true, "shelter": true,
	"plant_trees": true, "farm": true, "bootstrap": true, "mine_ore": true, "smelt": true, "iron_age": true, "enchanting_table": true,
	"interact_entity": true, "attack_entity": true, "equip_item": true,
}

// safeReason keeps a reason code only if it is in the closed catalogue, so a
// free-text reason never reaches a sentence an anonymous caller reads.
func safeReason(r string) string {
	if r == "" || events.KnownReasonCode(r) {
		return r
	}
	return other
}

// safeDim keeps a dimension name only if it is in the closed list.
func safeDim(d string) string {
	if d == "" {
		return ""
	}
	for _, n := range dimension.Names {
		if n == d {
			return d
		}
	}
	return other
}

// safeWorld drops a world that is not shaped like a roster slug.
func safeWorld(w string) string {
	if roster.ValidWorld(w) {
		return w
	}
	return ""
}

// KnownTemplate reports a name from the units' closed template list, which is
// safe to show anyone.
func KnownTemplate(t string) bool { return templates[t] }

func safeTemplate(t string) string {
	if t == "" || templates[t] {
		return t
	}
	return other
}

// payload holds the optional keys a stored event may carry. The analytic
// columns of a stored row win over the same key here; the payload form is
// what an older row or a replay fixture has.
type payload struct {
	Reason     string `json:"reason_code"`
	Cause      int64  `json:"cause_ref"`
	Template   string `json:"template"`
	DurationMS int64  `json:"duration_ms"`
	// TotalMS is a roll-up's run time, read when the store has no duration column.
	TotalMS int64     `json:"total_ms"`
	Count   int       `json:"count"`
	Last    time.Time `json:"last"`
	Anchor  string    `json:"anchor"`
	// Task holds an id that is not a UUID, which the row's task_id cannot.
	Task  string `json:"task"`
	World string `json:"world"`
	Dim   string `json:"dim"`
	// ReasonText is a unit's own words, so it is read here and never carried on.
	ReasonText string `json:"reason_text"`
}

// From converts a stored event. A payload that is not the expected object is
// treated as empty rather than failing the whole evaluation.
func From(e events.Event) Event {
	var p payload
	_ = json.Unmarshal(e.Payload, &p)
	reason := p.Reason
	if e.ReasonCode != "" {
		reason = e.ReasonCode
	}
	cause := p.Cause
	if e.CauseRef != nil {
		cause = *e.CauseRef
	}
	ms := p.DurationMS
	if e.DurationMS != nil {
		ms = int64(*e.DurationMS)
	}
	if ms == 0 {
		ms = p.TotalMS
	}
	task := taskOf(e)
	if task == "" {
		task = p.Task
	}
	kind := e.Kind
	if kind == events.KindIdleRollup {
		kind = KindTaskRollup
	}
	return Event{
		ID: e.ID, Unit: e.Unit, At: e.At, Kind: kind, Task: task,
		Reason: safeReason(reason), Cause: cause, Template: safeTemplate(p.Template),
		Duration: time.Duration(ms) * time.Millisecond,
		Anchor:   p.Anchor,
		Count:    p.Count,
		Last:     p.Last,
		World:    safeWorld(p.World), Dim: safeDim(p.Dim),
		LostSession: kind == KindSession && slices.ContainsFunc(joinedStages, func(s string) bool { return strings.HasPrefix(p.ReasonText, s) }),
	}
}

// FromAll converts a slice, dropping nothing.
func FromAll(es []events.Event) []Event {
	out := make([]Event, len(es))
	for i, e := range es {
		out[i] = From(e)
	}
	return out
}

// Completions is how many finished tasks the event stands for.
func (e Event) Completions() int {
	switch e.Kind {
	case KindTaskDone:
		return 1
	case KindTaskRollup:
		return e.Count
	}
	return 0
}

// Useful reports whether the event is a completion.
func (e Event) Useful() bool { return e.Completions() > 0 }

func taskOf(e events.Event) string {
	if e.TaskID == nil {
		return ""
	}
	return e.TaskID.String()
}
