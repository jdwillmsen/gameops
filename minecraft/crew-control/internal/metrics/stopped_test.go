package metrics

import (
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

// The units-offline rule is offline units over offline series, so a stopped
// unit must be in neither.
func TestAStoppedUnitHasTheStoppedStateSeriesOnly(t *testing.T) {
	f := New([]string{"crew-01", "crew-02"})
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{
		{ID: "crew-01", State: telemetry.StateStopped}, {ID: "crew-02", State: telemetry.StateOffline},
	})
	series := func(unit string) map[string]float64 {
		out := map[string]float64{}
		for _, m := range families(t, f)["crew_fleet_unit_state"].Metric {
			if l := labelsOf(m); l["unit"] == unit {
				out[l["state"]] = m.GetGauge().GetValue()
			}
		}
		return out
	}
	if got := series("crew-01"); len(got) != 1 || got[telemetry.StateStopped] != 1 {
		t.Errorf("stopped unit series = %v", got)
	}
	if got := series("crew-02"); len(got) != len(States) || got[telemetry.StateOffline] != 1 {
		t.Errorf("offline unit series = %v", got)
	}

	f.ObservePoll(time.Unix(2, 0), []telemetry.UnitState{{ID: "crew-01", State: telemetry.StateIdle}})
	if got := series("crew-01"); len(got) != len(States) || got[telemetry.StateIdle] != 1 {
		t.Errorf("started again = %v", got)
	}
}
