package task

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

// moving finishes having moved a fixed number of items.
type moving struct {
	fakeSkill
	n int
}

func (m *moving) Progress() int { return m.n }

func TestAHaulThatMovedNothingIsCountedAsIdle(t *testing.T) {
	count := func(outcome string) float64 {
		return testutil.ToFloat64(metricTasksFinished.WithLabelValues(haulTemplate, outcome))
	}
	for _, c := range []struct {
		name  string
		moved int
		want  string
	}{
		{"an empty poll", 0, "idle"},
		{"a haul that moves a stack", 64, Done},
	} {
		idle, done := count("idle"), count(Done)
		h := newHarness(t, time.Minute, 1)
		h.r.newSkills = func(Template) ([]skill.Skill, error) {
			return []skill.Skill{&moving{fakeSkill: fakeSkill{name: haulTemplate, steps: 1}, n: c.moved}}, nil
		}
		tk, err := h.r.Submit(Template{Template: haulTemplate, Qty: 64})
		if err != nil {
			t.Fatal(err)
		}
		h.tick(3)
		if got := stateOf(t, h.r, tk.ID).State; got != Done {
			t.Fatalf("%s: state %s", c.name, got)
		}
		gotIdle, gotDone := count("idle")-idle, count(Done)-done
		if c.want == "idle" && (gotIdle != 1 || gotDone != 0) || c.want == Done && (gotIdle != 0 || gotDone != 1) {
			t.Errorf("%s: idle %v done %v, want one %s", c.name, gotIdle, gotDone, c.want)
		}
	}
}
