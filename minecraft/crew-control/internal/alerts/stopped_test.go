package alerts

import (
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

func TestAStoppedUnitResolvesItsAlertsAndRaisesNone(t *testing.T) {
	e := NewEngine(Defaults(), t0)
	lost := []telemetry.Status{st("a", false, nil, t0)}
	late := t0.Add(e.cfg.SilentFor)
	e.Poll(late, lost, states("a", "offline"))
	if a := find(e, "unit_silent.a"); a == nil || a.State != StateFiring {
		t.Fatalf("want the lost unit alerting, got %+v", a)
	}

	stopped := []telemetry.Status{{ID: "a", Name: "U-a", Stopped: true}}
	e.Poll(late.Add(time.Second), stopped, states("a", "stopped"))
	for _, a := range e.List() {
		if a.State == StateFiring {
			t.Errorf("still firing: %+v", a)
		}
	}

	// Silence is counted from when it was started again, not from before.
	back := late.Add(time.Hour)
	e.Poll(back, stopped, states("a", "stopped"))
	e.Poll(back.Add(time.Second), []telemetry.Status{{ID: "a", Name: "U-a"}}, states("a", "offline"))
	if a := find(e, "unit_silent.a"); a != nil && a.State == StateFiring {
		t.Errorf("alerted the moment it was started: %+v", a)
	}
}
