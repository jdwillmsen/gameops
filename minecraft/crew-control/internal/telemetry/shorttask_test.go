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

func queuedTasks(ids ...string) []recentTask {
	var out []recentTask
	for _, id := range ids {
		out = append(out, recentTask{ID: id, State: "queued"})
	}
	return out
}

func TestATaskPushedOutByQueuedWorkIsNotCountedWhenItReturns(t *testing.T) {
	var tr track
	a := ended("a", "done", 1000)
	poll(&tr, 1000, "")
	poll(&tr, 1001, "", a)
	poll(&tr, 1002, "", queuedTasks("q5", "q4", "q3", "q2", "q1")...)
	back := append(queuedTasks("q5", "q4", "q3", "q2"), a)
	if got := poll(&tr, 1003, "q1", back...); !same(got, []string{"task_started q1"}) {
		t.Errorf("counted again: %v", got)
	}
}

func TestATaskFirstSeenOnItsWayBackIsNotCounted(t *testing.T) {
	var tr track
	// Queued work hides an older task when the controller starts.
	poll(&tr, 1000, "", queuedTasks("q5", "q4", "q3", "q2", "q1")...)
	back := append(queuedTasks("q5", "q4", "q3", "q2"), ended("old", "done", 900))
	if got := poll(&tr, 1001, "q1", back...); !same(got, []string{"task_started q1"}) {
		t.Errorf("an older task was counted: %v", got)
	}
}

func TestAQueuedTaskThatEndsBetweenPollsIsCounted(t *testing.T) {
	var tr track
	poll(&tr, 1000, "")
	later := recentTask{ID: "later", State: "cancelled"}
	poll(&tr, 1001, "", later, recentTask{ID: "first", State: "queued"})
	if got := poll(&tr, 1002, "", later, ended("first", "done", 1001)); !same(got, []string{"task_done first"}) {
		t.Errorf("got %v", got)
	}
}

func TestAUnitClockThatStepsBackHidesNothing(t *testing.T) {
	var tr track
	a := ended("a", "done", 2000)
	poll(&tr, 1000, "", a)
	if got := poll(&tr, 1001, "", ended("b", "failed", 500), a); !same(got, []string{"task_failed b"}) {
		t.Errorf("got %v", got)
	}
}

func TestAFullListOfUnknownTasksSaysSomeMayBeMissing(t *testing.T) {
	var tr track
	poll(&tr, 1000, "", ended("a", "done", 1000))
	var burst []recentTask
	for _, id := range []string{"f", "e", "d", "c", "b"} {
		burst = append(burst, ended(id, "done", 1001))
	}
	es := tr.observe(observation{online: true, recent: burst}, time.Unix(1001, 0))
	if len(es) != 6 || es[0].Kind != "tasks_missed" {
		t.Errorf("got %v", kinds(es))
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

func TestTasksEndedWithoutAVerdictAreNotReportedAgain(t *testing.T) {
	var tr track
	poll(&tr, 1000, "")
	poll(&tr, 1001, "a")
	if got := poll(&tr, 1002, "b"); !same(got, []string{"task_ended a", "task_started b"}) {
		t.Fatalf("no verdict: %v", got)
	}
	if got := poll(&tr, 1003, ""); !same(got, []string{"task_ended b"}) {
		t.Fatalf("no verdict: %v", got)
	}
	if got := poll(&tr, 1004, "", ended("b", "done", 1003), ended("a", "done", 1002)); len(got) != 0 {
		t.Errorf("counted twice: %v", got)
	}
}

func TestAFullListOfWaitingWorkIsNotReportedAsMissed(t *testing.T) {
	var tr track
	poll(&tr, 1000, "", ended("a", "done", 1000))
	if got := poll(&tr, 1001, "", queuedTasks("q5", "q4", "q3", "q2", "q1")...); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestARedeliveredTaskHasItsSecondEndReported(t *testing.T) {
	for name, rerun := range map[string]func(*track) []string{
		"seen running": func(tr *track) []string { return poll(tr, 1003, "a") },
		"seen queued": func(tr *track) []string {
			return poll(tr, 1003, "", recentTask{ID: "a", State: "queued"})
		},
	} {
		var tr track
		poll(&tr, 1000, "")
		poll(&tr, 1001, "a")
		poll(&tr, 1002, "")
		rerun(&tr)
		if got := poll(&tr, 1004, "", ended("a", "done", 1004)); !same(got, []string{"task_done a"}) {
			t.Errorf("%s: %v", name, got)
		}
		if got := poll(&tr, 1005, "", ended("a", "done", 1004)); len(got) != 0 {
			t.Errorf("%s: counted twice: %v", name, got)
		}
	}
}
