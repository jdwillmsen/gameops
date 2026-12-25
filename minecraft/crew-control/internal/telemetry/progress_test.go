package telemetry

import (
	"strconv"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

func TestProgressAtOnlyNamesUnitsOnATask(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &Poller{units: []roster.Unit{{ID: "busy"}, {ID: "idle"}},
		statuses: make([]Status, 2), tracks: []track{{taskID: "t", progressAt: at}, {progressAt: at}}}
	_, got := p.SnapshotWithProgress()
	if len(got) != 1 || !got["busy"].Equal(at) {
		t.Fatalf("progress = %v", got)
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

// A retry's progress time paired with the old task would read as progress.
func TestSnapshotWithProgressIsOnePollOnly(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &Poller{units: []roster.Unit{{ID: "u"}}, statuses: make([]Status, 1), tracks: make([]track, 1)}
	poll := func(n int) {
		p.mu.Lock()
		defer p.mu.Unlock()
		id := strconv.Itoa(n)
		p.statuses[0] = Status{ID: "u", Task: &TaskSummary{ID: id}}
		p.tracks[0] = track{taskID: id, progressAt: base.Add(time.Duration(n))}
		p.shared = nil
	}
	poll(0)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for n := 1; ; n++ {
			select {
			case <-stop:
				return
			default:
				poll(n)
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 200000 {
		snap, progress := p.SnapshotWithProgress()
		if want := base.Add(time.Duration(atoi(t, snap[0].Task.ID))); !progress["u"].Equal(want) {
			t.Fatalf("task %s paired with progress from %s", snap[0].Task.ID, progress["u"].Sub(base))
		}
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
