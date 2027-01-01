package lifecycle

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAStoppedUnitIsNotFailedAndReadsAsStopped(t *testing.T) {
	s := newSim(t)
	at := Reading{Reached: true, InWorld: true}
	s.run(time.Minute, at)
	if s.state() != Ready {
		t.Fatalf("state = %q", s.state())
	}
	changes := len(s.log)

	s.units[0].Stopped = true
	s.run(time.Hour, Reading{})
	if len(s.log) != changes {
		t.Fatalf("stopping recorded %+v", s.log[changes:])
	}
	mux := http.NewServeMux()
	(&API{Tracker: s.tr, Visible: func(*http.Request, string) bool { return true }}).Mount(mux, nil)
	for _, path := range []string{"/v1/units", "/v1/units?state=stopped"} {
		if code, body := get(t, mux, path); code != http.StatusOK || !strings.Contains(body, `"state":"stopped"`) {
			t.Errorf("%s = %d %s", path, code, body)
		}
	}

	// Started again, it has a new pod's time to come up before it has failed.
	s.units[0].Stopped = false
	s.run(provisionBudget-time.Minute, Reading{})
	if got := s.path()[changes:]; len(got) != 0 {
		t.Errorf("failed within its time to come up: %v", got)
	}
	s.run(time.Minute+5*time.Second, Reading{})
	if got := s.path()[changes:]; !slices.Equal(got, []State{Failed}) {
		t.Errorf("never came up = %v", got)
	}
}

func TestAStoppedUnitThatIsRemovedRetires(t *testing.T) {
	s := newSim(t)
	s.run(time.Minute, Reading{Reached: true, InWorld: true})
	s.units[0].Stopped = true
	s.run(time.Minute, Reading{})
	s.units = nil
	s.run(2*LostAfter, Reading{})
	if s.state() != Retired {
		t.Errorf("state = %q, path %v", s.state(), s.path())
	}
}
