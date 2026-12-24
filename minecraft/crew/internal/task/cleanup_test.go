package task

import (
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func TestADueCleanupRunsAheadOfTheQueueAndIsATask(t *testing.T) {
	h := newHarness(t, time.Hour, 0)
	cleanup := &fakeSkill{name: "remove_scaffold", order: &h.order}
	due := true
	h.r.SetCleanup(func() (skill.Skill, bool) {
		if !due {
			return nil, false
		}
		due = false
		return cleanup, true
	})
	if _, err := h.r.Submit(Template{Template: "gather_and_deposit"}); err != nil {
		t.Fatal(err)
	}
	h.tick(4)

	if len(h.order) == 0 || h.order[0] != "remove_scaffold" {
		t.Fatalf("ran %v, want the cleanup first", h.order)
	}
	var seen bool
	for _, task := range h.r.List() {
		seen = seen || task.Template == "remove_scaffold" && task.State == Done
	}
	if !seen {
		t.Errorf("no finished cleanup among %+v", h.r.List())
	}
}
