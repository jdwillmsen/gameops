package lifecycle

import (
	"testing"
	"time"
)

// A started pod says hello before the mounted registry is reloaded, so the
// reload must not take back what it said.
func TestAHelloSentBeforeTheStartIsReadSurvivesIt(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, Reading{Reached: true, InWorld: true})
	s.units[0].Stopped = true
	s.run(time.Hour, Reading{})
	if _, err := s.tr.Hello("crew-01", "s2", PhaseReady, "kit_failed", Facts{}, s.now); err != nil {
		t.Fatal(err)
	}
	s.units[0].Stopped = false
	s.run(time.Second, Reading{Reached: true, InWorld: true})
	r, _ := s.tr.Get("crew-01")
	if r.State != Ready || r.Reason != "kit_failed" || r.Degraded != "kit_failed" || !r.Hello {
		t.Errorf("record = %s %q degraded %q hello %v", r.State, r.Reason, r.Degraded, r.Hello)
	}
}
