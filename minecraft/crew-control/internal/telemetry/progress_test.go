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

// The skill name is the unit's own word and the status is public, so only the
// one name the rules read passes through.
func TestTaskSkillIsClosed(t *testing.T) {
	for in, want := range map[string]string{"smelt": "smelt", "Steve at 1 2 3": "other", "": ""} {
		got := closedTask(&TaskSummary{ID: "t", Skill: in})
		if got.Skill != want || got.ID != "t" {
			t.Errorf("%q: %+v", in, got)
		}
	}
	if closedTask(nil) != nil {
		t.Error("no task stays no task")
	}
}
