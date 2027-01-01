package lifecycle

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

func TestHistoryLeavesOutTransitionsFromAHiddenWorld(t *testing.T) {
	s := newSim(t)
	s.tr = New(nil)
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	s.run(time.Minute, inWorld)
	history := func(context.Context, events.Query) (events.Page, error) {
		return events.Page{Events: []events.Event{
			Event(Change{Unit: "crew-01", World: "hidden", To: Ready, At: s.now, SessionID: "old0"}),
			Event(Change{Unit: "crew-01", World: s.units[0].World, To: Ready, At: s.now, SessionID: "new1"}),
		}}, nil
	}
	mux := http.NewServeMux()
	(&API{Tracker: s.tr, History: history, Visible: func(_ *http.Request, w string) bool { return w != "hidden" }}).Mount(mux, nil)
	if _, body := get(t, mux, "/v1/units/crew-01/lifecycle"); strings.Contains(body, "old0") || !strings.Contains(body, "new1") {
		t.Errorf("history = %s", body)
	}
}
