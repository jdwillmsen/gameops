package telemetry

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// withPhase is a unit's state with the phase it says and whether it is in the
// world.
func withPhase(phase string, spawned bool) string {
	body := stateKnownWithTask
	if !spawned {
		body = strings.Replace(body, `"spawned":true`, `"spawned":false`, 1)
	}
	return strings.Replace(body, `"version":"dev",`, `"version":"dev","phase":"`+phase+`",`, 1)
}

// Every user of a poll reads Status, Live or the unit states, so a parked unit
// that reads there as unanswered is unanswered everywhere.
func TestPollerReadsAParkedUnitOutOfTheWorldAsUnanswered(t *testing.T) {
	unit := newFakeUnit(t, stateKnownWithTask)
	p := NewPoller(rosterFor(t, unit.server.URL), &http.Client{}, time.Second)
	ctx := context.Background()
	p.tick(ctx)

	unit.set(200, withPhase("parked", false))
	p.tick(ctx)
	if !p.Snapshot()[0].Online {
		t.Fatal("one poll must not flip the unit offline")
	}
	p.tick(ctx)
	s := p.Snapshot()[0]
	if s.Online || !s.Lost || s.Health != nil || s.Task != nil {
		t.Errorf("parked status = %+v, want as unanswered", s)
	}
	if lv, ok := p.Live("crew-01"); !ok || lv.Online || lv.Inventory != nil {
		t.Errorf("parked live = %+v, want as unanswered", lv)
	}
	if got := stateOf(s, false); got != StateOffline {
		t.Errorf("parked state = %q, want %q", got, StateOffline)
	}

	// Brought back, it says nothing of parking while it is still joining.
	unit.set(200, withPhase("", false))
	p.tick(ctx)
	if s := p.Snapshot()[0]; !s.Online || s.Lost {
		t.Errorf("unparked status = %+v, want online", s)
	}
}

func TestPollerKeepsAUnitThatIsNotBothParkedAndOut(t *testing.T) {
	for name, body := range map[string]string{
		"leaving":  withPhase("parked", true),
		"draining": withPhase("draining", false),
	} {
		t.Run(name, func(t *testing.T) {
			unit := newFakeUnit(t, body)
			p := NewPoller(rosterFor(t, unit.server.URL), &http.Client{}, time.Second)
			p.tick(context.Background())
			p.tick(context.Background())
			if !p.Snapshot()[0].Online {
				t.Error("want online")
			}
		})
	}
}
