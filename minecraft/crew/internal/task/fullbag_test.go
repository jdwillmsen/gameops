package task

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func TestAGatherWithABagFullOfItsTargetStartsAtTheChest(t *testing.T) {
	snap := belief.Snapshot{Spawned: true}
	snap.Inventory = []belief.Item{{Slot: 0, Name: "wooden_pickaxe", Count: 1}}
	for slot := 1; slot < 36; slot++ {
		snap.Inventory = append(snap.Inventory, belief.Item{Slot: slot, Name: "cobblestone", Count: 64})
	}
	skills, err := Expand(tpl(), nil, func() belief.Snapshot { return snap })
	if err != nil {
		t.Fatal(err)
	}
	if err := skills[0].Ready(snap); err != nil {
		t.Fatal(err)
	}
	if got := skills[0].Name(); got != "deposit_chest" {
		t.Errorf("first skill = %s, want the deposit", got)
	}
}

func TestAFullBagOrChestStallsTheTask(t *testing.T) {
	for name, cause := range map[string]error{"bag": skill.ErrInventoryFull, "chest": skill.ErrChestFull} {
		h := newHarness(t, time.Minute, 1)
		fail := &fakeSkill{name: "deposit_chest", failWith: fmt.Errorf("gave up: %w", cause)}
		h.r = NewRunner(func(Template) ([]skill.Skill, error) { return []skill.Skill{fail}, nil },
			h.act, func() belief.Snapshot { return h.snap }, time.Minute, h.log)
		task, err := h.r.Submit(tpl())
		if err != nil {
			t.Fatal(err)
		}
		h.tick(5)
		if got := stateOf(t, h.r, task.ID); got.State != Failed || !got.Stalled {
			t.Errorf("%s: state %s, stalled %v", name, got.State, got.Stalled)
		}
	}
}

type unloadingSkill struct {
	fakeSkill
	name string
	left int
}

func (u *unloadingSkill) Name() string { return u.name }
func (u *unloadingSkill) Step(ctx context.Context, a skill.Actuator) (skill.Status, error) {
	u.name = "deposit_chest"
	return u.fakeSkill.Step(ctx, a)
}
func (u *unloadingSkill) Unloaded() (int, bool) { return u.left, true }

func TestUnloadingRenamesTheStepAndRestartsItsCount(t *testing.T) {
	h := newHarness(t, time.Minute, 1)
	// One more arrives in the tick the bag is emptied in.
	h.snap.Inventory = []belief.Item{{Name: "cobblestone", Count: 65}}
	u := &unloadingSkill{fakeSkill: fakeSkill{steps: 100}, name: "mine_block", left: 64}
	h.r = NewRunner(func(Template) ([]skill.Skill, error) { return []skill.Skill{u}, nil },
		h.act, func() belief.Snapshot { return h.snap }, time.Minute, h.log)
	task, err := h.r.Submit(tpl())
	if err != nil {
		t.Fatal(err)
	}
	h.tick(2)
	if got := stateOf(t, h.r, task.ID); got.Skill != "deposit_chest" || got.Progress != 1 {
		t.Errorf("skill %s, progress %d", got.Skill, got.Progress)
	}
}
