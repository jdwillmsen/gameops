package telemetry

import (
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

func TestProgressAtOnlyNamesUnitsOnATask(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &Poller{units: []roster.Unit{{ID: "busy"}, {ID: "idle"}},
		tracks: []track{{taskID: "t", progressAt: at}, {progressAt: at}}}
	got := p.ProgressAt()
	if len(got) != 1 || !got["busy"].Equal(at) {
		t.Fatalf("ProgressAt = %v", got)
	}
}
