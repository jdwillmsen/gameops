package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// unitKinds are the events a unit emits about itself, as opposed to the ones
// the poller derives from its status. The list is closed: a unit cannot
// introduce a kind the console has no colour or meaning for.
var unitKinds = map[string]string{
	"kit_failed":    SevWarn,
	"died":          SevWarn,
	"respawned":     SevInfo,
	"session_error": SevWarn,
	"movement_clip": SevWarn,
}

// reasonCodes mirrors the unit's closed catalogue. A code outside it is
// stored as other: an unknown code is a unit newer than this controller, and
// refusing the event would lose the failure it reports.
var reasonCodes = map[string]bool{
	"missing_tool": true, "kit_chunk_not_loaded": true, "kit_no_path": true, "kit_chest_timeout": true,
	"kit_visit_timeout": true, "session_lost": true, "deposit_rejected": true, "no_pickup": true,
	"no_reachable_target": true, "trap_climb_failed": true, "inventory_desync": true,
	"chunk_not_loaded": true, "no_path": true, "other": true,
	"placement_failed": true, "no_progress": true, "unit_died": true, "unsafe_nearby": true,
	"dimension_changed": true, "inventory_full": true, "chest_full": true,
	// The clipping reasons of movement_clip, from the unit's act package.
	"predicted_inside_block": true, "corrected_inside_block": true, "corrected_in_free_space": true,
	// The codes of a lifecycle transition.
	"declared": true, "pod_unreachable": true, "token_rejected": true, "world_mismatch": true,
	"declaration_mismatch": true, "auth_failed": true, "protocol_mismatch": true, "spawn_timeout": true,
	"join_failed": true, "name_collision": true, "heartbeat_lost": true, "operator_drain": true,
	"declared_retire": true, "drain_timeout": true, "unit_draining": true, "return_incomplete": true,
	"release_incomplete": true, "retired": true, "retry": true,
	"operator_undrain": true, "operator_unpark": true, "return_abandoned": true,
	// The code of a rubberbanding event, which crew-control raises itself.
	"movement_corrected": true,
}

// KnownReasonCode reports whether code is in the units' closed catalogue.
func KnownReasonCode(code string) bool { return reasonCodes[code] }

// UnitEvent is a unit's own report of something that happened to it. It has no
// position field on purpose.
type UnitEvent struct {
	Kind        string    `json:"kind"`
	At          time.Time `json:"at"`
	ReasonCode  string    `json:"reason_code"`
	Reason      string    `json:"reason"`
	SessionID   string    `json:"session_id"`
	CrewVersion string    `json:"crew_version"`
	Attempt     *int      `json:"attempt"`
}

var ErrUnitEvent = errors.New("events: bad unit event")

// FromUnit validates a unit's event and turns it into a row for unit. now
// stands in for a missing or implausible timestamp: the controller's clock is
// the one history is ordered by.
func FromUnit(unit string, u UnitEvent, now time.Time) (Event, error) {
	sev, ok := unitKinds[u.Kind]
	if !ok {
		return Event{}, fmt.Errorf("%w: kind %q", ErrUnitEvent, u.Kind)
	}
	if u.SessionID != "" && !sessionIDShape.MatchString(u.SessionID) {
		return Event{}, fmt.Errorf("%w: session_id", ErrUnitEvent)
	}
	if u.Attempt != nil && (*u.Attempt < 0 || *u.Attempt > 1<<15-1) {
		return Event{}, fmt.Errorf("%w: attempt", ErrUnitEvent)
	}
	at := u.At
	if at.IsZero() || at.After(now.Add(time.Minute)) || at.Before(now.Add(-CauseWindow)) {
		at = now
	}
	code := u.ReasonCode
	if code != "" && !reasonCodes[code] {
		code = "other"
	}
	// The text is a unit's own words and may name places, so it stays short
	// and goes only into the payload an operator reads.
	payload, _ := json.Marshal(map[string]string{"reason_text": boundText(u.Reason)})
	e := Event{Unit: unit, At: at, Kind: u.Kind, Severity: sev, Payload: payload,
		ReasonCode: code, SessionID: u.SessionID, Attempt: u.Attempt}
	e.CrewVersion = CleanVersion(u.CrewVersion)
	return e, nil
}

// CleanSession returns s if it has the shape of a unit's session id, else
// empty: a polled value is the unit's own word and is stored only if it looks
// like what the unit generates.
func CleanSession(s string) string {
	if sessionIDShape.MatchString(s) {
		return s
	}
	return ""
}

// CleanVersion returns v if it is a plausible build label, else empty.
func CleanVersion(v string) string {
	if len(v) <= 32 && !strings.ContainsFunc(v, func(r rune) bool { return r == ' ' || unicode.IsControl(r) }) {
		return v
	}
	return ""
}

func boundText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > ReasonTextMax {
		s = s[:ReasonTextMax]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
