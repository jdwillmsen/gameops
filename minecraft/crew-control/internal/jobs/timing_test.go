package jobs

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

func TestViewMarksTheLongestChainByRunTime(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	step := func(key string, id uuid.UUID, state string, deps ...string) Step {
		return Step{Key: key, WorkID: &id, State: state, DependsOn: deps}
	}
	j := Job{Steps: []Step{
		step("long", ids[0], StepDone),
		step("short", ids[1], StepDone),
		step("last", ids[2], StepRunning, "long", "short"),
	}}
	v := viewOf(j, map[uuid.UUID]time.Duration{ids[0]: 30 * time.Second, ids[1]: 10 * time.Second, ids[2]: time.Hour})
	long, short, last := v.Steps[0], v.Steps[1], v.Steps[2]
	if !long.Critical || *long.SlackS != 0 || short.Critical || *short.SlackS != 20 {
		t.Fatalf("long=%+v short=%+v", long, short)
	}
	// An unfinished step has no run time, whatever the queue says of its item.
	if last.Critical || last.SlackS != nil {
		t.Fatalf("last=%+v", last)
	}
}

func TestJobRunTimesComeFromTheQueue(t *testing.T) {
	r := newRig(t, "crew-01")
	j := r.job(step("a"))
	r.tick()
	it := r.item(r.get(j.ID), "a")
	r.run(it, work.Running, "")
	if _, err := r.work.Apply(ctx, it.Unit, it.ID, work.Done, 100, ""); err != nil {
		t.Fatal(err)
	}
	r.tick()
	got := r.get(j.ID)
	ran := runTimes(ctx, r.s, []Job{got})
	if _, ok := ran[it.ID]; !ok {
		t.Fatalf("no run time for the done step: %v", ran)
	}
	if v := viewOf(got, ran); !v.Steps[0].Critical {
		t.Fatalf("step = %+v", v.Steps[0])
	}
}
