package telemetry

import (
	"encoding/json"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func scopeUnits(in []Status, s scope.Scope) []Status {
	if s.All() {
		return in
	}
	out := []Status{}
	for _, u := range in {
		if s.Unit(u.ID) {
			out = append(out, u)
		}
	}
	return out
}

func scopeFeed(in []Event, s scope.Scope) []Event {
	if s.All() {
		return in
	}
	out := []Event{}
	for _, e := range in {
		if s.Row(e.Unit, e.World) {
			out = append(out, e)
		}
	}
	return out
}

// scopePositions sends none while several worlds are in view: their
// coordinates would be drawn on one map.
func scopePositions(in []Position, s scope.Scope) []Position {
	if s.All() && !s.Mixed() {
		return in
	}
	out := []Position{}
	if s.Mixed() {
		return out
	}
	for _, p := range in {
		if s.Unit(p.ID) {
			out = append(out, p)
		}
	}
	return out
}

// scopeJobs keeps the jobs whose every step is for a unit in scope. A job
// with no step yet names no world, so a narrowed view leaves it out.
func scopeJobs(data []byte, s scope.Scope) ([]byte, bool) {
	if s.All() {
		return data, true
	}
	var in struct {
		Jobs []json.RawMessage `json:"jobs"`
	}
	if json.Unmarshal(data, &in) != nil {
		return nil, false
	}
	out := []json.RawMessage{}
	for _, raw := range in.Jobs {
		var j struct {
			Steps []struct {
				Unit string `json:"unit"`
			} `json:"steps"`
		}
		if json.Unmarshal(raw, &j) != nil || len(j.Steps) == 0 {
			continue
		}
		keep := true
		for _, st := range j.Steps {
			keep = keep && s.Unit(st.Unit)
		}
		if keep {
			out = append(out, raw)
		}
	}
	b, err := json.Marshal(map[string]any{"jobs": out})
	return b, err == nil
}
