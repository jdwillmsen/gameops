package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// Kind is the history kind of a transition.
const Kind = "lifecycle"

// restorePages bounds the read of one unit's or every retired unit's history.
const restorePages = 100

// recent is how much of a unit's history is read to tell whether it has been in
// service.
const recent = 50

type payload struct {
	From     State  `json:"from"`
	To       State  `json:"to"`
	Name     string `json:"name,omitempty"`
	World    string `json:"world,omitempty"`
	Hello    bool   `json:"hello,omitempty"`
	Parked   bool   `json:"parked,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Facts    *Facts `json:"facts,omitempty"`
	// EverReady and Degraded are carried on every change, since only the
	// latest one is read to restore a unit.
	EverReady bool   `json:"ever_ready,omitempty"`
	Degraded  string `json:"degraded,omitempty"`
	Drain     *Drain `json:"drain,omitempty"`
}

// Event is a change as history stores it. It has no position.
func Event(c Change) events.Event {
	sev := events.SevInfo
	if c.To == Failed || c.Degraded != "" && c.To == Ready {
		sev = events.SevWarn
	}
	body, _ := json.Marshal(payload{From: c.From, To: c.To, Name: c.Name, World: c.World, Hello: c.Hello, Parked: c.Parked, Attempts: c.Attempts, Facts: c.Facts,
		EverReady: c.EverReady, Degraded: c.Degraded, Drain: c.Drain})
	e := events.Event{Unit: c.Unit, At: c.At, Kind: Kind, Severity: sev, ReasonCode: c.Reason,
		SessionID: c.SessionID, Payload: body}
	if c.Facts != nil {
		e.CrewVersion = c.Facts.CrewVersion
	}
	return e
}

func changeOf(e events.Event) (Change, bool) {
	var p payload
	if json.Unmarshal(e.Payload, &p) != nil || p.To == none {
		return Change{}, false
	}
	return Change{Unit: e.Unit, Name: p.Name, World: p.World, From: p.From, To: p.To, Reason: e.ReasonCode,
		SessionID: e.SessionID, At: e.At, Hello: p.Hello, Parked: p.Parked, Attempts: p.Attempts, Facts: p.Facts,
		EverReady: p.EverReady, Degraded: p.Degraded, Drain: p.Drain}, true
}

// Latest reads the latest change of each of units, and of every unit ever
// retired. It fails as a whole: a partial answer would read as units that
// have no history.
func Latest(ctx context.Context, query func(context.Context, events.Query) (events.Page, error), units []string) ([]Change, error) {
	var out []Change
	seen := map[string]bool{}
	keep := func(es []events.Event) {
		for _, e := range es {
			if c, ok := changeOf(e); ok && !seen[c.Unit] {
				seen[c.Unit] = true
				out = append(out, c)
			}
		}
	}
	for _, id := range units {
		page, err := query(ctx, events.Query{Unit: id, Kind: Kind, Limit: recent})
		if err != nil {
			return nil, fmt.Errorf("lifecycle history of %s: %w", id, err)
		}
		before := len(out)
		keep(page.Events)
		// History written before changes carried it says so only by having
		// been in service.
		if len(out) > before {
			for _, e := range page.Events {
				c, ok := changeOf(e)
				if !ok {
					continue
				}
				// What came before a retirement was another unit of this name.
				if c.To == Retired {
					break
				}
				if c.From.InService() || c.To.InService() {
					out[before].EverReady = true
					break
				}
			}
		}
	}
	q := events.Query{Kind: Kind, ReasonCode: ReasonRetired, Limit: 200}
	for range restorePages {
		page, err := query(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("retired units: %w", err)
		}
		keep(page.Events)
		if page.Next == nil {
			return out, nil
		}
		q.Cursor = *page.Next
	}
	return nil, fmt.Errorf("retired units: more than %d pages", restorePages)
}
