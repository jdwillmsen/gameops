package skill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// shaftShop is the shaft's rock with a shop's tool wear and crafting.
func shaftShop(t *testing.T) *shop {
	return newShop(newRig(t, mineWorld(), feetAt(3, 1, 3)))
}

func (s *shop) shaft(t *testing.T) Skill {
	t.Helper()
	sk, err := NewMineShaft(s.world, s.self, shaftSpec(4, 1, 3), WithLogger(&s.log))
	if err != nil {
		t.Fatal(err)
	}
	return NewToolUpkeep(s.world, s.self, chestPos, "pickaxe", sk, WithLogger(&s.log))
}

func TestUpkeepKeepsAShaftInPickaxes(t *testing.T) {
	// 1 breaks in the middle of a step, 6 is worn out at the start and 20
	// wears out on the way down.
	for _, uses := range []int{1, 6, 20} {
		s := shaftShop(t)
		s.tool(0, idStonePick, uses)
		s.stockChest(26, idOakLog, 8)
		up := s.shaft(t)

		st, err := s.run(t, up, 20000, nil)
		if st != Done || err != nil {
			t.Fatalf("%d uses: status %v, err %v: %s", uses, st, err, s.events())
		}
		if got := up.(Progresser).Progress(); got < 15 {
			t.Errorf("%d uses: opened %d cells, want the whole plan", uses, got)
		}
		// The replacement is the unit's to keep, not part of what it dug.
		if s.have("stone_pickaxe")+s.have("wooden_pickaxe") < 1 {
			t.Errorf("%d uses: the new pickaxe was put away: %s", uses, s.events())
		}
		if n := chestCount(s.rig, idWoodenPick) + chestCount(s.rig, idStonePick) + chestCount(s.rig, idStick); n > 0 {
			t.Errorf("%d uses: %d tools or sticks deposited", uses, n)
		}
	}
}

func TestUpkeepWaitsForAPickaxeDownAShaft(t *testing.T) {
	s := shaftShop(t)
	up := s.shaft(t)
	w := up.(Waiter)

	s.run(t, up, 8000, func() bool { _, waiting := w.Waiting(); return waiting })
	if _, waiting := w.Waiting(); !waiting {
		t.Fatalf("not waiting: %s", s.events())
	}
	s.tool(0, idStonePick, stonePickUses)
	if st, err := s.run(t, up, 20000, nil); st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
}

func TestUpkeepForgetsAStuckPickaxeThatIsGone(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.fillSlots(0, len(s.inv))
	s.put(20, idStonePick, stonePickUses)
	up := s.miner(4)
	w := up.(Waiter)
	s.run(t, up, 4000, func() bool { reason, _ := w.Waiting(); return reason == stuckPickaxe })

	// The stowed pickaxe leaves, and there is now room and something to make
	// another from.
	s.inv = [36]slotStack{}
	for i := range s.inv {
		s.tell(i)
	}
	s.stockChest(3, idStonePick, 1)
	if st, err := s.run(t, up, 6000, nil); st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
}

func TestEachRefusedPlacementMovesTheCraftingTable(t *testing.T) {
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.put(9, idCobblestone, 3)
	s.put(10, idStick, 2)
	s.put(11, idTable, 1)
	u := s.miner(4).(*ToolUpkeep)

	cell := func() string {
		steps, err := u.craftSteps(s.self())
		if err != nil {
			t.Fatal(err)
		}
		for _, sk := range steps {
			if p, ok := sk.(*Place); ok {
				return fmt.Sprint(p.target)
			}
		}
		t.Fatal("no table is placed")
		return ""
	}
	first := cell()
	u.endChain(Failed, act.ErrRejected)
	if again := cell(); again == first {
		t.Errorf("tried %s again", first)
	}
}

// Wear is caught between steps, so only a pickaxe that goes all at once, as to
// another unit's hands or a command, leaves a shaft mid step without one.
func TestUpkeepCopesWithAPickaxeThatVanishesMidStep(t *testing.T) {
	s := shaftShop(t)
	s.tool(0, idStonePick, stonePickUses)
	s.stockChest(3, idStonePick, 1)
	gone := false
	s.onTick = func() {
		s.wear()
		// The first step opens one cell below ground, the second two.
		if !gone && s.breaks == 2 {
			gone, s.inv[0] = true, slotStack{}
			s.tell(0)
		}
	}
	st, err := s.run(t, s.shaft(t), 20000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %s", st, err, s.events())
	}
	if !gone || !strings.Contains(s.events(), "tool_replaced") {
		t.Errorf("gone %v: %s", gone, s.events())
	}
}
