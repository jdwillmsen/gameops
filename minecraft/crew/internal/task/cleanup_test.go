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
	}, nil)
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

func TestOnlyACleanupThatCouldNotBeDoneIsCounted(t *testing.T) {
	for name, end := range map[string]func(h *harness){
		"cancel": func(h *harness) {
			for _, x := range h.r.List() {
				if _, err := h.r.Cancel(x.ID); err != nil {
					t.Fatal(err)
				}
			}
		},
		"timeout": func(h *harness) { h.r.timeout = 0 },
		"death":   func(h *harness) { h.r.Died() },
		"session": func(h *harness) { h.r.SessionEnded() },
	} {
		h := newHarness(t, time.Hour, 0)
		due, counted := true, 0
		h.r.SetCleanup(func() (skill.Skill, bool) {
			if !due {
				return nil, false
			}
			due = false
			return &fakeSkill{name: "remove_scaffold", order: &h.order, steps: 100}, true
		}, func() { counted++ })
		h.tick(2)
		end(h)
		h.tick(2)
		want := 0
		if name == "cancel" || name == "timeout" {
			want = 1
		}
		if counted != want {
			t.Errorf("%s: counted %d times, want %d", name, counted, want)
		}
	}
}

func TestACleanupTheUnitKeepsDyingInIsCountedInTheEnd(t *testing.T) {
	h, counted := newHarness(t, time.Hour, 0), 0
	h.r.SetCleanup(func() (skill.Skill, bool) {
		return &fakeSkill{name: "remove_scaffold", order: &h.order, steps: 100}, true
	}, func() { counted++ })
	for range 2 * deathsPerFailure {
		h.tick(2)
		h.r.Died()
	}
	if counted != 2 {
		t.Errorf("counted %d times, want 2", counted)
	}
}
