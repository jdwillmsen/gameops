package alerts

import (
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

func TestAnOffboardedUnitResolvesItsAlertsAsRetired(t *testing.T) {
	e := NewEngine(Defaults(), t0)
	e.Poll(t0, []telemetry.Status{st("a", true, f32(20), t0)}, states("a", "dead"))
	if a := find(e, "unit_died.a"); a == nil || a.State != StateFiring {
		t.Fatalf("want the dead unit alerting, got %+v", a)
	}
	e.Offboarded = func(string) bool { return true }
	e.Poll(t0.Add(time.Second), []telemetry.Status{st("a", true, f32(20), t0)}, states("a", "dead"))
	a := find(e, "unit_died.a")
	if a == nil || a.State != StateResolved || a.Reason != "retired" {
		t.Fatalf("want resolved as retired, got %+v", a)
	}
}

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

func TestSilenceIsCountedFromWhenAParkedUnitIsBroughtBack(t *testing.T) {
	e := NewEngine(Defaults(), t0)
	parked := true
	e.Offboarded = func(string) bool { return parked }
	lost := []telemetry.Status{st("a", false, nil, t0)}
	back := t0.Add(e.cfg.SilentFor + time.Hour)
	e.Poll(back, lost, states("a", "offline"))

	parked = false
	e.Poll(back.Add(time.Second), lost, states("a", "offline"))
	if a := find(e, "unit_silent.a"); a != nil && a.State == StateFiring {
		t.Fatalf("alerted the moment it was brought back: %+v", a)
	}
	e.Poll(back.Add(e.cfg.SilentFor), lost, states("a", "offline"))
	if a := find(e, "unit_silent.a"); a == nil || a.State != StateFiring {
		t.Fatalf("want an alert once silent that long again, got %+v", a)
	}
}
