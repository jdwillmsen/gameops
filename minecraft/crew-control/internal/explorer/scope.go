package explorer

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
)

// eventWorld is the world an event's own payload recorded, empty when it
// recorded none.
func eventWorld(e events.Event) string {
	var p struct {
		World string `json:"world"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	return p.World
}

// narrow drops rows outside the worlds in view, and those of retired units
// unless they were asked for, by name or all together.
func (a *API) narrow(r *http.Request, in []events.Event, f Filter) []events.Event {
	s := a.Scope.Of(r)
	retired := map[string]bool{}
	if !f.IncludeRetired && a.Units != nil && a.Units.Started() {
		for _, u := range a.Units.List(true) {
			if u.State == lifecycle.Retired && !slices.Contains(f.Units, u.ID) {
				retired[u.ID] = true
			}
		}
	}
	if s.All() && len(retired) == 0 {
		return in
	}
	out := make([]events.Event, 0, len(in))
	for _, e := range in {
		if !retired[e.Unit] && (s.All() || s.Row(e.Unit, eventWorld(e))) {
			out = append(out, e)
		}
	}
	return out
}

// views adds each row's world: what the event recorded, else the unit's own.
func (a *API) rows(r *http.Request, es []events.Event) []view {
	out := views(es)
	var now map[string]string
	for i, e := range es {
		if out[i].World = eventWorld(e); out[i].World != "" || a.Units == nil || !a.Units.Started() {
			continue
		}
		if now == nil {
			now = map[string]string{}
			for _, u := range a.Units.List(true) {
				now[u.ID] = u.World
			}
		}
		out[i].World = now[e.Unit]
	}
	return out
}
