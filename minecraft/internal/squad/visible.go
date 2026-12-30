package squad

import (
	"net/http"
	"slices"
)

// narrowSquad leaves only the members the reader may see. A squad with none
// is not shown at all: its id and name belong to the hidden world too.
func narrowSquad(sq consoleSquad, visible func(unit string) bool) (consoleSquad, bool) {
	total := len(sq.Members)
	sq.Members = slices.DeleteFunc(slices.Clone(sq.Members), func(m consoleMember) bool { return !visible(m.Unit) })
	if len(sq.Members) == 0 && total > 0 {
		return sq, false
	}
	if len(sq.Members) < total {
		// An order's target is free text from the hidden side as much as ours.
		sq.Order = nil
	}
	if !visible(sq.Leader) {
		sq.Leader = ""
	}
	sq.Callouts = slices.DeleteFunc(slices.Clone(sq.Callouts), func(c consoleCallout) bool { return !visible(c.From) })
	return sq, true
}

func (a *API) visibleList(r *http.Request, in consoleList) consoleList {
	if a.Visible == nil {
		return in
	}
	visible := a.Visible(r)
	squads := []consoleSquad{}
	hidden := map[string]bool{}
	for _, sq := range in.Squads {
		if n, ok := narrowSquad(sq, visible); ok {
			squads = append(squads, n)
		} else {
			hidden[sq.ID] = true
		}
	}
	in.Squads = squads
	battalions := []Battalion{}
	for _, b := range in.Battalions {
		b.Squads = slices.DeleteFunc(slices.Clone(b.Squads), func(id string) bool { return hidden[id] })
		if !visible(b.Leader) {
			b.Leader = ""
		}
		if len(b.Squads) > 0 {
			battalions = append(battalions, b)
		}
	}
	in.Battalions = battalions
	return in
}
