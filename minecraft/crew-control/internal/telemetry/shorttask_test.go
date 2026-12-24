package telemetry

import (
	"testing"
	"time"
)

func ended(id, state string, at int) recentTask {
	made := time.Unix(int64(at), 0)
	return recentTask{ID: id, Template: "gather_and_deposit", State: state, Created: made, Updated: made.Add(100 * time.Millisecond)}
}

// poll observes one online poll and names the task events it raised.
func poll(tr *track, at int, cur string, recent ...recentTask) []string {
	o := observation{online: true, curID: cur, curTemplate: "haul", recent: recent}
	var out []string
	for _, e := range tr.observe(o, time.Unix(int64(at), 0)) {
		if e.Task != "" {
			out = append(out, e.Kind+" "+e.Task)
		}
	}
	return out
}

func TestTasksThatEndBetweenPollsAreReportedOnce(t *testing.T) {
	var tr track
	old := ended("old", "done", 900)
	if got := poll(&tr, 1000, "", old); len(got) != 0 {
		t.Fatalf("baseline reported %v", got)
	}
	a, b := ended("a", "failed", 1000), ended("b", "done", 1001)
	queued := recentTask{ID: "q", State: "queued"}
	if got := poll(&tr, 1002, "", queued, b, a, old); !same(got, []string{"task_failed a", "task_done b"}) {
		t.Errorf("short tasks: %v", got)
	}
	if got := poll(&tr, 1003, "", queued, b, a, old); len(got) != 0 {
		t.Errorf("counted twice: %v", got)
	}
}

func TestTheCurrentTaskIsReportedOnceAndBeforeTheNextStarts(t *testing.T) {
	var tr track
	poll(&tr, 1000, "")
	poll(&tr, 1001, "a")
	a, b := ended("a", "done", 1001), ended("b", "failed", 1001)
	b.Updated = a.Updated.Add(time.Millisecond)
	if got := poll(&tr, 1002, "c", b, a); !same(got, []string{"task_done a", "task_failed b", "task_started c"}) {
		t.Errorf("handover: %v", got)
	}
}

func TestAnOldTaskSlidingBackIntoTheListIsNotCountedAgain(t *testing.T) {
	var tr track
	old, a, b := ended("old", "done", 900), ended("a", "done", 1000), ended("b", "done", 1001)
	poll(&tr, 1000, "", b, a)
	// Queued work had pushed it out of the list; it returns once that starts.
	if got := poll(&tr, 1002, "", b, a, old); len(got) != 0 {
		t.Errorf("an older task was counted: %v", got)
	}
}

func TestNothingIsCountedAgainAfterARestartOrADrop(t *testing.T) {
	a := ended("a", "done", 1000)

	// The controller restarts while the unit cannot be reached.
	var tr track
	tr.observe(observation{}, time.Unix(1000, 0))
	if got := poll(&tr, 1001, "", a); len(got) != 0 {
		t.Errorf("after a controller restart: %v", got)
	}

	// The unit drops and comes back with the same list plus one finished while away.
	tr.observe(observation{}, time.Unix(1002, 0))
	b := ended("b", "failed", 1002)
	if got := poll(&tr, 1003, "", b, a); !same(got, []string{"task_failed b"}) {
		t.Errorf("after a drop: %v", got)
	}

	// A restarted unit starts with an empty list and new ids.
	poll(&tr, 1004, "")
	if got := poll(&tr, 1005, "", ended("c", "done", 1005)); !same(got, []string{"task_done c"}) {
		t.Errorf("after a unit restart: %v", got)
	}
}

func TestATaskEndedWithoutAVerdictIsNotReportedAgain(t *testing.T) {
	var tr track
	poll(&tr, 1000, "")
	poll(&tr, 1001, "a")
	if got := poll(&tr, 1002, ""); !same(got, []string{"task_ended a"}) {
		t.Fatalf("no verdict: %v", got)
	}
	if got := poll(&tr, 1003, "", ended("a", "done", 1002)); len(got) != 0 {
		t.Errorf("counted twice: %v", got)
	}
}
