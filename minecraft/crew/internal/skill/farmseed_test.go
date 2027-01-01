package skill

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	idCarrot int32 = 950 + iota
	idPotato
	idBeetrootSeeds
	idFarmHoe
)

// farmItems are only told to the rigs here: listed for every test, the ones
// with no creative entry would change what a creative build can place.
var farmItems = []protocol.ItemEntry{
	{Name: "minecraft:carrot", RuntimeID: int16(idCarrot)},
	{Name: "minecraft:potato", RuntimeID: int16(idPotato)},
	{Name: "minecraft:beetroot_seeds", RuntimeID: int16(idBeetrootSeeds)},
	{Name: "minecraft:iron_hoe", RuntimeID: int16(idFarmHoe)},
}

// seedRig is a raised farm_plot of ripe crop that drops no seed, with a chest
// holding the given stacks.
func seedRig(t *testing.T, crop string, carried int, stock ...slotStack) (*farmSim, Skill, *[27]slotStack) {
	t.Helper()
	f, chest := raisedSim(t, protocol.BlockPos{3, 1, 10}, farmPlotSoil, false)
	f.noSeeds = true
	items := append(slices.Clone(itemTable), farmItems...)
	f.r.Actuator.ItemNames(items)
	f.r.tracker.ItemNames(items)
	f.grows = crop
	f.seed = map[string]int32{"wheat": idWheatSeeds, "carrots": idCarrot, "potatoes": idPotato, "beetroot": idBeetrootSeeds}[crop]
	for x := raisedBeds.Min.X(); x <= raisedBeds.Max.X(); x++ {
		for z := raisedBeds.Min.Z(); z <= raisedBeds.Max.Z(); z++ {
			at := protocol.BlockPos{x, 2, z}
			if f.w.simWorld[at] == "wheat" {
				f.w.put(x, 2, z, crop, map[string]any{"growth": int32(7)})
			}
		}
	}
	if carried > 0 {
		f.r.give(0, f.seed, carried)
	}
	held := f.r.chestFor(chest)
	*held = [27]slotStack{}
	for i, s := range stock {
		s.id = int32(500 + i)
		held[i] = s
	}
	return f, NewFarm(f.w, f.r.self, raisedBeds, "", WithSeedChest(f.w, chest)), held
}

func stocked(held *[27]slotStack, item int32) int {
	n := 0
	for _, s := range held {
		if s.item == item {
			n += s.count
		}
	}
	return n
}

func runFarm(t *testing.T, f *farmSim, s Skill) string {
	t.Helper()
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := f.r.run(s, 20000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %q", st, err, report(s))
	}
	if f.r.jumps != 0 {
		t.Errorf("jumped %d times", f.r.jumps)
	}
	return report(s)
}

func TestFarmTakesTheMissingSeedFromTheChest(t *testing.T) {
	for _, crop := range []string{"wheat", "carrots", "potatoes", "beetroot"} {
		for _, carried := range []int{0, 5} {
			t.Run(crop, func(t *testing.T) {
				f, s, held := seedRig(t, crop, carried)
				held[0] = slotStack{340, 8, 500}
				held[1] = slotStack{f.seed, 40, 501}
				got := runFarm(t, f, s)
				if got != "harvested 24, replanted 24" || len(f.sown) != 24 || f.farmland() != 24 {
					t.Fatalf("carried %d: report %q, sowed %d, %d beds", carried, got, len(f.sown), f.farmland())
				}
				if left, bread := stocked(held, f.seed), stocked(held, 340); left != 16+carried || bread != 8 {
					t.Errorf("chest keeps %d seeds and %d bread, want %d and 8", left, bread, 16+carried)
				}
				if f.r.opens != 1 {
					t.Errorf("opened the chest %d times", f.r.opens)
				}
			})
		}
	}
}

func TestFarmLeavesBareOnlyWhatTheChestCannotFill(t *testing.T) {
	for _, stock := range []int{0, 10} {
		f, s, held := seedRig(t, "wheat", 5)
		if stock > 0 {
			held[0] = slotStack{idWheatSeeds, stock, 500}
		}
		got := runFarm(t, f, s)
		sown := 5 + stock
		want := "harvested 24, replanted " + strconv.Itoa(sown) + ", left " + strconv.Itoa(24-sown) + " bare (no wheat_seeds in the inventory or the chest)"
		if got != want || f.r.opens != 1 {
			t.Errorf("chest of %d: report %q after %d opens, want %q after one", stock, got, f.r.opens, want)
		}
	}
}

func TestFarmFinishesWhenTheSeedChestCannotBeUsed(t *testing.T) {
	f, _, _ := seedRig(t, "wheat", 0)
	s := NewFarm(f.w, f.r.self, raisedBeds, "", WithSeedChest(f.w, protocol.BlockPos{2, 1, 2}))
	got := runFarm(t, f, s)
	if !strings.HasPrefix(got, "harvested 24, replanted 0, left 24 bare (no wheat_seeds, and the chest could not be used: no chest at the target)") {
		t.Errorf("report %q", got)
	}
}

func TestFarmWithAFullBagSaysSoAboutSeed(t *testing.T) {
	f, s, held := seedRig(t, "wheat", 0)
	held[0] = slotStack{idWheatSeeds, 40, 500}
	for slot := range inventorySlots {
		f.r.give(slot, idCobblestone, 64)
	}
	got := runFarm(t, f, s)
	if !strings.Contains(got, "left 24 bare (no room in the inventory for wheat_seeds)") || stocked(held, idWheatSeeds) != 40 {
		t.Errorf("report %q, chest %d", got, stocked(held, idWheatSeeds))
	}
}

func TestFarmTillsABedGoneToDirtWithItsOwnHoe(t *testing.T) {
	for _, hoed := range []bool{true, false} {
		f, s, held := seedRig(t, "wheat", 0)
		held[0] = slotStack{idWheatSeeds, 40, 500}
		bed := protocol.BlockPos{8, 1, 10}
		if hoed {
			f.r.give(1, idFarmHoe, 1)
		}
		next := f.r.onWrite
		f.r.onWrite = func(pk packet.Packet) bool {
			if tx, ok := pk.(*packet.InventoryTransaction); ok {
				if u, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && u.HeldItem.Stack.NetworkID == idFarmHoe && f.w.simWorld[u.BlockPosition] == "dirt" {
					f.w.put(u.BlockPosition.X(), u.BlockPosition.Y(), u.BlockPosition.Z(), "farmland", nil)
					return true
				}
			}
			return next(pk)
		}
		// The bed turns once its crop is cut.
		tick := f.r.onTick
		turned := false
		f.r.onTick = func() {
			tick()
			if !turned && f.w.simWorld[protocol.BlockPos{8, 2, 10}] == "air" {
				f.w.put(bed.X(), bed.Y(), bed.Z(), "dirt", nil)
				turned = true
			}
		}
		got := runFarm(t, f, s)
		want := "harvested 24, replanted 24"
		if !hoed {
			want = "harvested 24, replanted 23, left 1 bare (1 turned to dirt and the unit has no hoe)"
		}
		if got != want {
			t.Errorf("hoe %v: report %q, want %q", hoed, got, want)
		}
	}
}

func TestFarmGivesUpABedTheHoeDoesNotTill(t *testing.T) {
	f, s, held := seedRig(t, "wheat", 0)
	held[0] = slotStack{idWheatSeeds, 40, 500}
	f.r.give(1, idFarmHoe, 1)
	tick, turned := f.r.onTick, false
	f.r.onTick = func() {
		tick()
		if !turned && f.w.simWorld[protocol.BlockPos{8, 2, 10}] == "air" {
			f.w.put(8, 1, 10, "dirt", nil)
			turned = true
		}
	}
	if got := runFarm(t, f, s); got != "harvested 24, replanted 23, left 1 bare (1 where the soil could not be tilled)" {
		t.Errorf("report %q", got)
	}
}

// The unit starts up on the field, cuts all of it and goes down for seed, and
// without a jump cannot get back to the middle.
func TestFarmSaysWhichBedsItCouldNotGetBackTo(t *testing.T) {
	f, _ := raisedSim(t, protocol.BlockPos{3, 1, 10}, []string{
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
		"fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff", "fffffffffff",
	}, false)
	f.noSeeds = true
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(11, 2, 11), OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(itemTable)
	chest := protocol.BlockPos{3, 1, 3}
	f.w.put(3, 1, 3, "chest", nil)
	held := f.r.chestFor(chest)
	held[0], held[1] = slotStack{idWheatSeeds, 64, 500}, slotStack{idWheatSeeds, 64, 501}
	s := NewFarm(f.w, f.r.self, Area{Min: protocol.BlockPos{6, 2, 6}, Max: protocol.BlockPos{16, 2, 16}}, "", WithSeedChest(f.w, chest))
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := f.r.run(s, 60000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %q", st, err, report(s))
	}
	left := 121 - len(f.sown)
	want := fmt.Sprintf("harvested 121, replanted %d, left %d bare (could not reach %d)", len(f.sown), left, left)
	if got := report(s); left == 0 || !strings.HasPrefix(got, want) {
		t.Errorf("report %q, want %q", got, want)
	}
}

func TestFarmNamesWhyEachSeedIsShort(t *testing.T) {
	f := newFarmSim(t)
	items := append(slices.Clone(itemTable), farmItems...)
	f.r.tracker.ItemNames(items)
	wheat, carrot := protocol.BlockPos{9, 1, 10}, protocol.BlockPos{10, 1, 10}
	for name, c := range map[string]struct {
		seeds seedFetch
		want  string
	}{
		"one never came": {seedFetch{want: map[string]int{"carrot": 1}},
			"no carrot in the inventory or the chest; ran out of wheat_seeds"},
		"no room for one": {seedFetch{want: map[string]int{"carrot": 1, "wheat_seeds": 1}, full: true, held: map[string]int{"carrot": 9}},
			"no room in the inventory for carrot; no wheat_seeds in the inventory or the chest"},
		"chest unusable": {seedFetch{want: map[string]int{"carrot": 1}, err: errors.New("no path")},
			"no carrot, and the chest could not be used: no path; ran out of wheat_seeds"},
	} {
		farm := NewFarm(f.w, f.r.self, farmPlot, "").(*Farm)
		c.seeds.made = true
		farm.seeds, farm.cells = &c.seeds, []protocol.BlockPos{wheat, carrot}
		farm.was[wheat], farm.was[carrot] = "wheat", "carrots"
		if got := farm.bareWhy(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestFarmResumedOnTheWayToTheChestStillSows(t *testing.T) {
	f, s, held := seedRig(t, "wheat", 0)
	held[0] = slotStack{idWheatSeeds, 40, 500}
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	f.stepUntil(t, s, func(farm *Farm) bool { return farm.phase == fmFetch })
	s.(Resumer).Resume()
	f.finish(t, s)
	if got := report(s); got != "harvested 24, replanted 24" {
		t.Errorf("report %q", got)
	}
}

// The server has moved the stack before the unit reads its answer.
func TestFarmResumedAfterTheSeedLeftTheChestTakesNoMore(t *testing.T) {
	f, s, held := seedRig(t, "wheat", 0)
	held[0] = slotStack{idWheatSeeds, 64, 500}
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	f.stepUntil(t, s, func(*Farm) bool { return stocked(held, idWheatSeeds) < 64 })
	s.(Stopper).Stop(f.r)
	s.(Resumer).Resume()
	f.finish(t, s)
	if got, left := report(s), stocked(held, idWheatSeeds); got != "harvested 24, replanted 24" || left != 40 {
		t.Errorf("report %q, chest keeps %d seeds, want 40", got, left)
	}
}

// There is room for more seed only once some of what is carried is in the
// ground.
func TestFarmSowsWhatItCarriesBeforeFetchingMore(t *testing.T) {
	f := newFarmSim(t)
	f.noSeeds = true
	plot := Area{Min: protocol.BlockPos{8, 1, 9}, Max: protocol.BlockPos{20, 1, 13}}
	for x := plot.Min.X(); x <= plot.Max.X(); x++ {
		for z := plot.Min.Z(); z <= plot.Max.Z(); z++ {
			f.w.put(x, 0, z, "farmland", nil)
		}
	}
	chest := protocol.BlockPos{3, 1, 3}
	f.w.put(3, 1, 3, "chest", nil)
	held := f.r.chestFor(chest)
	held[0] = slotStack{idWheatSeeds, 8, 500}
	f.r.give(0, idWheatSeeds, 64)
	for slot := 1; slot < inventorySlots; slot++ {
		f.r.give(slot, idCobblestone, 64)
	}
	s := NewFarm(f.w, f.r.self, plot, "wheat", WithSeedChest(f.w, chest))
	got := runFarm(t, f, s)
	if got != "harvested 0, replanted 65" || stocked(held, idWheatSeeds) != 7 || f.r.opens != 1 {
		t.Errorf("report %q, chest keeps %d seeds after %d opens, want all 65 beds sown from one visit", got, stocked(held, idWheatSeeds), f.r.opens)
	}
}

// A fence all round the field, with a stone on each side to climb it by, and the
// seed outside.
func TestFarmComesBackOverAFenceWithSeed(t *testing.T) {
	f, _, _ := seedRig(t, "wheat", 0)
	for p, name := range f.w.simWorld {
		if p.Y() == 1 && name != "farmland" && name != "water" {
			f.w.put(p.X(), 1, p.Z(), "air", nil)
		}
	}
	for i := int32(4); i <= 16; i++ {
		for _, p := range []protocol.BlockPos{{i, 1, 4}, {i, 1, 16}, {4, 1, i}, {16, 1, i}} {
			f.w.put(p.X(), 1, p.Z(), "oak_fence", nil)
		}
	}
	f.w.put(3, 1, 10, "stone", nil)
	f.w.put(5, 1, 10, "stone", nil)
	for p, name := range f.w.simWorld {
		if name == "oak_fence" {
			f.w.props[p] = f.w.fenceArms(p)
		}
	}
	chest := protocol.BlockPos{2, 1, 14}
	f.w.put(chest.X(), chest.Y(), chest.Z(), "chest", nil)
	f.r.chestFor(chest)[0] = slotStack{id: 500, item: idWheatSeeds, count: 64}
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(5, 1, 7), OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(append(slices.Clone(itemTable), farmItems...))

	s := NewFarm(f.w, f.r.self, raisedBeds, "", WithSeedChest(f.w, chest))
	st := Running
	for tick := 0; tick < 6000 && st == Running; tick++ {
		st, _ = s.Step(t.Context(), f.r)
	}
	if st != Done || len(f.r.cleared) != 24 || f.w.count("wheat") != 24 {
		t.Errorf("status %v, cut %d, sown %d, want all 24 cut and sown again", st, len(f.r.cleared), f.w.count("wheat"))
	}
}
