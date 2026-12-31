package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// The most worn copy of a tool is dug with, so worn ones are used up and do not
// collect on the hotbar.
func TestDiggingUsesTheMostWornCopyOfTheBestTool(t *testing.T) {
	t.Parallel()
	pct := func(n int) *int { return &n }
	s := belief.Snapshot{Inventory: []belief.Item{
		{Slot: 0, Name: "stone_axe", Count: 1},
		{Slot: 1, Name: "wooden_axe", Count: 1, DurabilityPct: pct(2)},
		{Slot: 2, Name: "stone_axe", Count: 1, DurabilityPct: pct(8)},
		{Slot: 20, Name: "stone_axe", Count: 1, DurabilityPct: pct(1)},
		{Slot: 3, Name: "stone_pickaxe", Count: 1},
		{Slot: 4, Name: "stone_pickaxe", Count: 1, DurabilityPct: pct(8)},
	}}
	if got, ok := toolToUseUp(s, "axe"); !ok || got.Slot != 2 {
		t.Errorf("axe slot = %d, %v; want 2", got.Slot, ok)
	}
	if got, _, ok := bestPickaxe(s, 0); !ok || got.Slot != 4 {
		t.Errorf("pickaxe slot = %d, %v; want 4", got.Slot, ok)
	}
}

// Without upkeep nothing replaces a tool, so the next one held elsewhere has to
// be picked up once the worn one breaks: stone dug by hand drops nothing.
func TestMineTakesUpTheNextPickaxeWhenTheWornOneBreaks(t *testing.T) {
	t.Parallel()
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idWoodenPick, woodenUses)
	s.tool(1, idWoodenPick, 1)
	st, err := s.run(t, NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", 8, 0), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %d cobblestone", st, err, s.have("cobblestone"))
	}
}

func TestShaftTakesUpTheNextPickaxeWhenTheWornOneBreaks(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	s := newShop(newRig(t, w, feetAt(3, 1, 3)))
	s.tool(0, idWoodenPick, woodenUses)
	s.tool(1, idWoodenPick, 1)
	st, err := s.run(t, newShaft(t, w, s.rig, oreSpec(4), nil), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if d := s.damage; s.inv[1].item == idWoodenPick || d[s.inv[0].id] == 0 {
		t.Errorf("slot 1 = %+v, slot 0 worn by %d", s.inv[1], d[s.inv[0].id])
	}
}

// Named and enchanted tools are somebody's: a plain one that can do the job is
// used up first, however worn the special one is.
func TestDiggingUsesPlainToolsBeforeNamedOrEnchantedOnes(t *testing.T) {
	t.Parallel()
	pct := func(n int) *int { return &n }
	named := &protocol.ItemStack{NBTData: map[string]any{"display": map[string]any{"Name": "Keeper"}}}
	ench := &protocol.ItemStack{NBTData: map[string]any{"ench": []any{map[string]any{"id": int16(15), "lvl": int16(3)}}}}
	item := func(slot int, name string, left int, wire *protocol.ItemStack) belief.Item {
		return belief.Item{Slot: slot, Name: name, Count: 1, DurabilityPct: pct(left), Wire: wire}
	}
	for _, c := range []struct {
		name string
		kind string
		need int
		inv  []belief.Item
		want int
	}{
		{"named is spared", "pickaxe", 0, []belief.Item{item(0, "stone_pickaxe", 5, named), item(1, "stone_pickaxe", 90, nil)}, 1},
		{"enchanted is spared", "pickaxe", 0, []belief.Item{item(0, "stone_pickaxe", 5, ench), item(1, "stone_pickaxe", 90, nil)}, 1},
		{"a lesser plain one that does the job", "pickaxe", 0, []belief.Item{item(0, "diamond_pickaxe", 5, ench), item(1, "wooden_pickaxe", 90, nil)}, 1},
		{"only a named one reaches the tier", "pickaxe", 2, []belief.Item{item(0, "wooden_pickaxe", 90, nil), item(1, "iron_pickaxe", 50, named)}, 1},
		{"nothing plain", "pickaxe", 0, []belief.Item{item(0, "stone_pickaxe", 50, named), item(1, "stone_pickaxe", 5, ench)}, 1},
		{"a named axe is spared", "axe", 0, []belief.Item{item(0, "stone_axe", 5, named), item(1, "stone_axe", 90, nil)}, 1},
		{"a lesser plain axe", "axe", 0, []belief.Item{item(0, "diamond_axe", 5, ench), item(1, "wooden_axe", 90, nil)}, 1},
	} {
		m := &Mine{tool: c.kind, minTier: c.need}
		if got, ok := m.toolStack(belief.Snapshot{Inventory: c.inv}); !ok || got.Slot != c.want {
			t.Errorf("%s: slot %d, %v; want %d", c.name, got.Slot, ok, c.want)
		}
	}
}

// The actuator brings up the least damaged stored copy, so a worn one stored
// ahead of a sound one no longer holds an upgrade back.
func TestUpkeepUpgradesPastAWornCopyStoredAhead(t *testing.T) {
	spent := 5
	inner := NewMineBlockWith(simWorld{}, nil, "iron_ore", "raw_iron", "pickaxe", 1, 0, NeedTier(1))
	up := NewToolUpkeep(simWorld{}, nil, chestPos, "pickaxe", inner).(*ToolUpkeep)
	name, _, _ := up.stowed(belief.Snapshot{Inventory: []belief.Item{
		{Slot: 0, Name: "wooden_pickaxe", Count: 1},
		{Slot: 10, Name: "stone_pickaxe", Count: 1, DurabilityPct: &spent},
		{Slot: 20, Name: "stone_pickaxe", Count: 1},
	}})
	if name != "stone_pickaxe" {
		t.Errorf("stowed = %q, want stone_pickaxe", name)
	}
}

// handsOver puts a new pickaxe on the hotbar a while after the last one broke,
// as a server that tops a unit's gear up does. It returns how long the unit has
// been without one.
func handsOver(s *shop, after int) *int {
	without := new(int)
	s.onTick = func() {
		s.wear()
		if carries(s.self(), "pickaxe") {
			return
		}
		// Not the slot the old one left: a drop lands there.
		if *without++; *without == after {
			s.tool(5, idWoodenPick, woodenUses)
		}
	}
	return without
}

func TestMineWaitsForAPickaxeInPlaceOfTheOneThatBroke(t *testing.T) {
	t.Parallel()
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idWoodenPick, 1)
	handsOver(s, 100)
	st, err := s.run(t, NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", 8, 0), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v: %d cobblestone", st, err, s.have("cobblestone"))
	}
}

func TestMineGivesUpOnAPickaxeThatNeverComes(t *testing.T) {
	t.Parallel()
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idWoodenPick, 1)
	without := handsOver(s, 0)
	st, err := s.run(t, NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", 8, 0), 8000, nil)
	if st != Failed || err == nil || err.Error() != "no pickaxe in inventory" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if *without < toolWait || *without > toolWait+100 {
		t.Errorf("gave up after %d ticks without a pickaxe, want about %d", *without, toolWait)
	}
	if s.breaks != 1 {
		t.Errorf("%d blocks broken, want none without a pickaxe", s.breaks)
	}
}

func TestMineKeepsThePickaxeWaitAcrossAnInterruption(t *testing.T) {
	t.Parallel()
	s := newShop(newRig(t, toolWorld(), feetAt(2, 1, 2)))
	s.tool(0, idWoodenPick, 1)
	without := handsOver(s, 0)
	m := NewMineBlock(s.world, s.self, "stone", "cobblestone", "pickaxe", 8, 0)
	if _, err := s.run(t, m, 8000, func() bool { return *without >= 80 }); err != nil && *without < 80 {
		t.Fatal(err)
	}
	if interrupt(t, s.rig, m, 0) {
		t.Fatal("finished before the interruption")
	}
	st, err := s.run(t, m, 8000, nil)
	if st != Failed || err == nil || err.Error() != "no pickaxe in inventory" {
		t.Fatalf("status %v, err %v", st, err)
	}
	// Restarting the wait would add another toolWait ticks after the 80
	// already spent; keeping it leaves the total near toolWait.
	if *without > toolWait+60 {
		t.Errorf("gave up after %d ticks without a pickaxe, want about %d", *without, toolWait)
	}
}

func TestShaftWaitsForAPickaxeInPlaceOfTheOneThatBroke(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	s := newShop(newRig(t, w, feetAt(3, 1, 3)))
	s.tool(0, idWoodenPick, 1)
	handsOver(s, 100)
	st, err := s.run(t, newShaft(t, w, s.rig, oreSpec(4), nil), 8000, nil)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestShaftGivesUpOnAPickaxeThatNeverComes(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	s := newShop(newRig(t, w, feetAt(3, 1, 3)))
	s.tool(0, idWoodenPick, 1)
	without := handsOver(s, 0)
	st, err := s.run(t, newShaft(t, w, s.rig, oreSpec(4), nil), 8000, nil)
	if st != Failed || err == nil || err.Error() != "no pickaxe in inventory" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if *without < toolWait {
		t.Errorf("gave up after %d ticks without a pickaxe, want %d", *without, toolWait)
	}
	if s.breaks != 1 {
		t.Errorf("%d blocks broken, want none without a pickaxe", s.breaks)
	}
}

func TestShaftKeepsThePickaxeWaitAcrossAnInterruption(t *testing.T) {
	t.Parallel()
	w := mineWorld()
	s := newShop(newRig(t, w, feetAt(3, 1, 3)))
	s.tool(0, idWoodenPick, 1)
	without := handsOver(s, 0)
	m := newShaft(t, w, s.rig, oreSpec(4), nil)
	if _, err := s.run(t, m, 8000, func() bool { return *without >= 80 }); err != nil && *without < 80 {
		t.Fatal(err)
	}
	if interrupt(t, s.rig, m, 0) {
		t.Fatal("finished before the interruption")
	}
	st, err := s.run(t, m, 8000, nil)
	if st != Failed || err == nil || err.Error() != "no pickaxe in inventory" {
		t.Fatalf("status %v, err %v", st, err)
	}
	// Restarting the wait would add another toolWait ticks after the 80
	// already spent; keeping it leaves the total near toolWait.
	if *without > toolWait+60 {
		t.Errorf("gave up after %d ticks without a pickaxe, want about %d", *without, toolWait)
	}
}
