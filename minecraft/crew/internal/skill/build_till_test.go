package skill

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

const (
	idHoe        int32 = 230
	idBucket     int32 = 231
	idStoneHoe   int32 = 232
	idDiamondHoe int32 = 233
)

func init() {
	itemTable = append(itemTable,
		protocol.ItemEntry{Name: "minecraft:wooden_hoe", RuntimeID: int16(idHoe)},
		protocol.ItemEntry{Name: "minecraft:bucket", RuntimeID: int16(idBucket)},
		protocol.ItemEntry{Name: "minecraft:stone_hoe", RuntimeID: int16(idStoneHoe)},
		protocol.ItemEntry{Name: "minecraft:diamond_hoe", RuntimeID: int16(idDiamondHoe)})
}

// tillSite is a farm site worked by a unit outside creative mode from a chest.
type tillSite struct {
	*farmSite
	cells []BuildCell
	chest protocol.BlockPos
	// wear is the tills each hoe has in it, and fresh those in any after the
	// first when that one is worn.
	wear, fresh, used int
	broke             bool
	// events is the beds tilled and the crops planted, in order.
	events []protocol.BlockPos
}

var tillChest = protocol.BlockPos{0, 1, 0}

// newTillSite stocks the chest with what the blueprint lists and no more,
// spread as a server would: tools and buckets one to a slot.
func newTillSite(t *testing.T, name string, rotation int, without ...string) *tillSite {
	t.Helper()
	w := flatWorld(22)
	s := &tillSite{
		farmSite: &farmSite{w: w, cw: clickWorld{w, map[protocol.BlockPos]map[string]any{}}},
		chest:    tillChest, wear: 1000,
	}
	s.r = newRig(t, w, feetAt(1, 1, 1))
	s.r.alsoPlaces = map[int32]string{idOakLog: "oak_log", idWheatSeeds: "wheat_seeds"}
	s.plan(t, name, rotation, without...)
	s.r.onWrite = func(pk packet.Packet) bool {
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return false
		}
		u, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
		if !ok || !slices.Contains([]int32{idHoe, idStoneHoe, idDiamondHoe}, u.HeldItem.Stack.NetworkID) {
			return false
		}
		at := u.BlockPosition
		if w[at] != "dirt" && w[at] != "grass_block" {
			return false
		}
		if u.BlockFace == 1 && w[above(at)] == "air" {
			w[at] = "farmland"
			s.events = append(s.events, at)
			if s.used++; s.used >= s.wear {
				s.used, s.broke = 0, true
				if s.fresh > 0 {
					s.wear = s.fresh
				}
			}
		}
		return true
	}
	// The broken hoe goes once the click that broke it has left the actuator.
	s.r.onTick = func() {
		if !s.broke {
			return
		}
		s.broke = false
		for slot, held := range s.r.inv {
			if held.item == idHoe && held.count > 0 {
				s.r.give(slot, 0, 0)
				return
			}
		}
	}
	return s
}

// plan clears the site for a farm and stocks the chest for it, keeping the unit
// and what it carries.
func (s *tillSite) plan(t *testing.T, name string, rotation int, without ...string) {
	t.Helper()
	w, cells := s.w, farmCells(t, name, rotation)
	s.cells, s.order, s.events = cells, nil, nil
	w.fill("air", 0, 1, 0, 21, 6, 21)
	w[tillChest] = "chest"
	clear(s.cw.states)
	s.r.send(&packet.MovePlayer{EntityRuntimeID: 1, Position: feetAt(1, 1, 1).Add(mgl32.Vec3{0, 1.62, 0}), Mode: packet.MoveModeTeleport, OnGround: true})
	bp, err := blueprint.LoadFS(blueprints.Files, name+".json")
	if err != nil {
		t.Fatal(err)
	}
	*s.r.chestFor(tillChest) = [27]slotStack{}
	slot, stack := 0, int32(600)
	put := func(item string, n int) {
		stack++
		s.r.chestFor(tillChest)[slot] = slotStack{itemID(t, item), n, stack}
		slot++
	}
	for _, m := range bp.Materials {
		left := m.Count
		for _, skip := range without {
			if m.Item == skip {
				left = 0
			}
		}
		for one := m.Item == "water_bucket" || m.Item == "wooden_hoe"; left > 0; {
			n := min(left, 64)
			if one {
				n = 1
			}
			put(m.Item, n)
			left -= n
		}
	}
	readBack(s.r, s.cw, w, cells, func(BuildCell) {})
	read := s.r.onPlaced
	s.r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		s.order = append(s.order, at)
		read(u, at, yaw)
		if w[at] == "water" {
			s.cw.states[at] = map[string]any{"liquid_depth": int32(0)}
		}
		if blueprint.Crop(w[at]) {
			s.events = append(s.events, at)
		}
		if s.after != nil {
			s.after(at)
		}
	}
}

func itemID(t *testing.T, name string) int32 {
	t.Helper()
	for _, e := range itemTable {
		if e.Name == "minecraft:"+name {
			return int32(e.RuntimeID)
		}
	}
	t.Fatalf("no item %q in the rig", name)
	return 0
}

func (s *tillSite) run(t *testing.T) BuildReport {
	t.Helper()
	chest := s.chest
	b := NewBuild(s.cw, s.r.self, BuildSpec{Cells: s.cells, Materials: &chest}, WithScaffold(record(t)))
	if st, err := s.r.run(b, 120000); st != Done || err != nil {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
	return b.Report()
}

func (s *tillSite) stock(item int32) int {
	n := 0
	for _, held := range s.r.chestFor(s.chest) {
		if held.item == item {
			n += held.count
		}
	}
	return n
}

func (s *tillSite) count(block string) int {
	n := 0
	for _, c := range s.cells {
		if s.w[c.Pos] == block {
			n++
		}
	}
	return n
}

func TestBuildInSurvivalTillsAndPlantsTheLibraryFarms(t *testing.T) {
	for _, name := range farms {
		for _, rotation := range []int{90, 180} {
			s := newTillSite(t, name, rotation)
			// The automatic farm's channel ends at the edge of its plan.
			dry := 0
			if name == "auto_crop_farm" {
				dry = 1
			}
			rep := s.run(t)
			if wrong := s.wrong(s.cells); len(wrong) != dry || rep.Placed != rep.Total-dry || rep.Cleared != 0 || len(rep.Lacking) != 0 {
				t.Fatalf("%s turned %d: wrong %v, report %+v", name, rotation, wrong, rep)
			}
			// Water goes in before any bed is tilled, and each crop follows its
			// own bed.
			for i, at := range s.events {
				if s.w[at] == "farmland" {
					continue
				}
				if bed := (protocol.BlockPos{at.X(), at.Y() - 1, at.Z()}); i == 0 || s.events[i-1] != bed {
					t.Fatalf("%s turned %d: the crop at %v did not follow its bed: %v", name, rotation, at, s.events[max(0, i-3):i+1])
				}
			}
			again := s.run(t)
			if again.Placed != 0 || again.Cleared != 0 || again.AlreadyCorrect != again.Total-dry {
				t.Errorf("%s turned %d: a finished farm was worked again: %+v", name, rotation, again)
			}
		}
	}
}

func TestBuildInSurvivalTillsTheSoilAlreadyThere(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "dirt")
	for i, bed := range bedCells(s.cells) {
		s.w[bed] = []string{"grass_block", "dirt"}[i%2]
	}
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 0 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// Without a hoe no bed or crop is touched, nor what stands in their cells, and
// the channel the beds would have walled stays dry.
func TestBuildInSurvivalWithoutAHoeLeavesTheBeds(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
	beds := bedCells(s.cells)
	s.w[beds[0]], s.w[beds[1]], s.w[above(beds[2])] = "stone", "grass_block", "oak_planks"
	rep := s.run(t)
	if s.w[beds[0]] != "stone" || s.w[beds[1]] != "grass_block" || s.w[above(beds[2])] != "oak_planks" || rep.Cleared != 0 {
		t.Fatalf("broke what it could not replace: %s, %s, %s, %+v", s.w[beds[0]], s.w[beds[1]], s.w[above(beds[2])], rep)
	}
	if !maps.Equal(rep.SkippedState, map[string]int{"farmland": 42, "wheat": 42}) || !maps.Equal(rep.Lacking, map[string]int{"wooden_hoe": 84}) {
		t.Fatalf("report %+v", rep)
	}
	if rep.Uncontained != 7 || rep.Placed != rep.Total-91 || s.count("water") != 0 || s.count("dirt") != 0 {
		t.Fatalf("report %+v, dirt %d", rep, s.count("dirt"))
	}
}

// Water that would run off is left dry for that reason, with or without a
// bucket to pour it from.
func TestBuildInSurvivalAsksNoBucketForWaterItWillNotPour(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wooden_hoe", "water_bucket")
	rep := s.run(t)
	if rep.Uncontained != 7 || rep.Lacking["water_bucket"] != 0 || len(rep.SkippedItem) != 0 {
		t.Fatalf("report %+v", rep)
	}
}

func TestBuildInSurvivalFetchesAnotherHoe(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	s.wear = 30
	s.r.chestFor(s.chest)[26] = slotStack{idHoe, 1, 700}
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total || len(rep.Lacking) != 0 || s.stock(idHoe) != 0 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A hoe that breaks with no other in the chest ends the build with the beds it
// made planted, and nothing broken.
func TestBuildInSurvivalSaysTheHoeGaveOut(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	s.wear = 10
	rep := s.run(t)
	if s.count("farmland") != 10 || s.count("wheat") != 10 || rep.Cleared != 0 {
		t.Fatalf("%d beds, %d crops, %+v", s.count("farmland"), s.count("wheat"), rep)
	}
	if !maps.Equal(rep.SkippedState, map[string]int{"farmland": 32, "wheat": 32}) || !maps.Equal(rep.Lacking, map[string]int{"wooden_hoe": 64}) {
		t.Fatalf("report %+v", rep)
	}
}

func TestBuildInSurvivalWithoutSeedsBreaksNoStandingCrop(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wheat_seeds")
	bed := bedCells(s.cells)[3]
	s.w[bed], s.w[above(bed)] = "farmland", "carrots"
	rep := s.run(t)
	if s.w[above(bed)] != "carrots" || rep.Cleared != 0 {
		t.Fatalf("crop %s, %+v", s.w[above(bed)], rep)
	}
	if s.count("farmland") != 42 || !maps.Equal(rep.SkippedState, map[string]int{"wheat": 42}) || !maps.Equal(rep.Lacking, map[string]int{"wheat_seeds": 42}) {
		t.Fatalf("report %+v", rep)
	}
}

func TestBuildInSurvivalWithoutBucketsStillPlants(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "water_bucket")
	channel := protocol.BlockPos{}
	for _, c := range s.cells {
		if c.Block == "water" {
			channel = c.Pos
		}
	}
	s.w[channel] = "stone"
	rep := s.run(t)
	if s.w[channel] != "stone" || rep.Cleared != 0 || s.count("wheat") != 42 {
		t.Fatalf("channel %s, %+v", s.w[channel], rep)
	}
	if !maps.Equal(rep.SkippedItem, map[string]int{"water": 7}) || !maps.Equal(rep.Lacking, map[string]int{"water_bucket": 7}) {
		t.Fatalf("report %+v", rep)
	}
}

// Short grass over a bed stops a hoe, and the seed takes its place.
func TestBuildInSurvivalClearsWhatStandsWhereACropGoes(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := bedCells(s.cells)[8]
	s.w[bed], s.w[above(bed)] = "grass_block", "short_grass"
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A bed that reverts is tilled again before its crop goes in, whether found so
// under the seed or after the crop was trampled off it.
func TestBuildInSurvivalTillsAgainABedThatTurned(t *testing.T) {
	for _, trampled := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		bed := bedCells(s.cells)[10]
		if trampled {
			// The list has no seed to spare for the one the fall knocked out.
			s.r.chestFor(s.chest)[26] = slotStack{idWheatSeeds, 1, 700}
			sown := 0
			s.after = func(at protocol.BlockPos) {
				if s.w[at] == "wheat" {
					if sown++; sown == 42 {
						s.w[bed], s.w[above(bed)] = "dirt", "air"
					}
				}
			}
		} else {
			s.refuse(bed, 1)
		}
		rep := s.run(t)
		if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 0 {
			t.Errorf("trampled %v: wrong %v, report %+v", trampled, wrong, rep)
		}
	}
}

func TestBuildInSurvivalRetriesAHoeClickAndGivesUpTheBed(t *testing.T) {
	for _, ignored := range []int{1, 1000} {
		s := newTillSite(t, "wheat_field", 0)
		bed := bedCells(s.cells)[10]
		next, left := s.r.onWrite, ignored
		s.r.onWrite = func(pk packet.Packet) bool {
			if tx, ok := pk.(*packet.InventoryTransaction); ok && left > 0 {
				if u, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && u.BlockPosition == bed && u.HeldItem.Stack.NetworkID == idHoe {
					left--
					return true
				}
			}
			return next(pk)
		}
		rep := s.run(t)
		given := 0
		if ignored > 1 {
			given = 1
		}
		if rep.SkippedState["farmland"] != given || rep.SkippedState["wheat"] != given || rep.Placed != rep.Total-2*given {
			t.Errorf("ignored %d: report %+v", ignored, rep)
		}
	}
}

func TestBuildClicksASeedAgainWhenTheFirstClickIsSwallowed(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := bedCells(s.cells)[10]
	next, swallowed := s.r.onWrite, false
	s.r.onWrite = func(pk packet.Packet) bool {
		if tx, ok := pk.(*packet.InventoryTransaction); ok && !swallowed {
			if u, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && u.BlockPosition == bed && u.HeldItem.Stack.NetworkID == idWheatSeeds {
				swallowed = true
				return true
			}
		}
		return next(pk)
	}
	rep := s.run(t)
	if wrong := s.wrong(s.cells); !swallowed || len(wrong) > 0 || rep.Placed != rep.Total {
		t.Fatalf("swallowed %v: wrong %v, report %+v", swallowed, wrong, rep)
	}
}

func waterCells(cells []BuildCell) int {
	n := 0
	for _, c := range cells {
		if c.Block == "water" {
			n++
		}
	}
	return n
}

// An emptied bucket keeps a slot of its own and a unit never stores one by
// itself, so a few water builds would leave no room for anything else.
func TestBuildInSurvivalGivesBackTheBucketsItEmptied(t *testing.T) {
	s := newTillSite(t, "sugar_cane", 0)
	s.r.give(35, idBucket, 1)
	// A full one, as a build that stopped short leaves, is poured and goes back.
	s.r.give(34, extraBlocks["water_bucket"], 1)
	full, empty := 0, 0
	tick := s.r.onTick
	s.r.onTick = func() {
		tick()
		full, empty = max(full, s.r.have("water_bucket")), max(empty, s.r.have("bucket")-1)
	}
	for i, name := range []string{"sugar_cane", "wheat_field", "carrot_field", "pumpkin_melon"} {
		if i > 0 {
			s.plan(t, name, 0)
		}
		rep := s.run(t)
		// No unit places cane.
		want := map[string]int{}
		if name == "sugar_cane" {
			want["reeds is air"] = 70
		}
		if wrong := s.wrong(s.cells); !maps.Equal(wrong, want) || len(rep.Lacking) != 0 {
			t.Fatalf("%s: wrong %v, report %+v", name, wrong, rep)
		}
		if mine, back := s.r.have("bucket"), s.stock(idBucket); mine != 1 || back != waterCells(s.cells) || s.r.have("water_bucket") != 0 {
			t.Fatalf("%s: the unit holds %d empty buckets and the chest %d", name, mine, back)
		}
	}
	if full != 1 || empty != 1 {
		t.Fatalf("the unit held %d full and %d emptied buckets at once", full, empty)
	}
}

func TestBuildInSurvivalEndsWellWhenTheEmptiesCannotGoBack(t *testing.T) {
	for _, gone := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		if gone {
			poured := 0
			s.after = func(at protocol.BlockPos) {
				if s.w[at] == "water" {
					if poured++; poured == 7 {
						s.w[s.chest] = "air"
					}
				}
			}
		} else {
			// Something else takes each slot as it is freed.
			tick := s.r.onTick
			s.r.onTick = func() {
				tick()
				chest := s.r.chestFor(s.chest)
				for i := range chest {
					if chest[i].count == 0 {
						chest[i] = slotStack{idCobblestone, 64, int32(900 + i)}
					}
				}
			}
		}
		// Only the last bucket is still to go back when the chest goes.
		kept := 7
		if gone {
			kept = 1
		}
		rep := s.run(t)
		if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total || s.r.have("bucket") != kept {
			t.Errorf("chest gone %v: wrong %v, %d buckets, report %+v", gone, wrong, s.r.have("bucket"), rep)
		}
	}
}

func TestBuildInSurvivalClearsNoCropCellItHasNoSeedFor(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wheat_seeds")
	bed := bedCells(s.cells)[8]
	s.w[bed], s.w[above(bed)] = "grass_block", "oak_planks"
	rep := s.run(t)
	if s.w[above(bed)] != "oak_planks" || rep.Cleared != 0 {
		t.Fatalf("broke what it had nothing to put back: %s, %+v", s.w[above(bed)], rep)
	}
}

// The hoe already carried is one of the kinds a farm needs, whatever it is made
// of, so it costs no room twice.
func TestBuildInSurvivalCountsTheHoeAlreadyCarried(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	s.r.give(0, idStoneHoe, 1)
	// Room for the five other kinds the field takes, and not one slot more.
	for slot := 1; slot < inventorySlots; slot++ {
		if slot < 4 || slot >= hotbarSlots {
			s.r.give(slot, idCoal, 1)
		}
	}
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// wornHoe puts a wooden hoe with uses left in the unit's first slot.
func (s *tillSite) wornHoe(uses int) {
	s.wear, s.fresh = uses, 59
	s.r.give(0, idHoe, 1)
	worn := instance(s.r.inv[0])
	// The click that takes the damage past 59 is the one that breaks it.
	worn.Stack.NBTData = map[string]any{"Damage": int32(60 - uses)}
	s.r.send(&packet.InventorySlot{WindowID: 0, Slot: 0, NewItem: worn})
}

func TestBuildInSurvivalReplacesNoMoreBedsThanTheHoeCanTill(t *testing.T) {
	for _, spare := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
		for _, bed := range bedCells(s.cells) {
			s.w[bed] = "oak_planks"
		}
		s.wornHoe(3)
		if spare {
			s.r.chestFor(s.chest)[26] = slotStack{idHoe, 1, 700}
		}
		rep := s.run(t)
		tilled := 3
		if spare {
			tilled = 42
		}
		if left := s.count("oak_planks"); left != 42-tilled || s.count("farmland") != tilled || rep.Cleared != tilled {
			t.Errorf("spare %v: %d planks left, %d beds, %+v", spare, left, s.count("farmland"), rep)
		}
		if !spare && rep.Lacking["wooden_hoe"] != 78 {
			t.Errorf("report %+v", rep)
		}
	}
}

// pockets the unit's whole stack of an item, as eating or spending it does.
func (s *tillSite) takeAll(item int32) {
	for slot, held := range s.r.inv {
		if held.item == item && held.count > 0 {
			s.r.give(slot, 0, 0)
		}
	}
}

// The last seed can go between the look for it and the click: eaten by a hungry
// unit, or spent on a click the world has not yet shown.
func TestBuildInSurvivalReadsAgainWhenTheSeedIsGone(t *testing.T) {
	for _, when := range []string{"before the first click", "before the second"} {
		for _, spare := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, spare %v", when, spare), func(t *testing.T) {
				s := newTillSite(t, "wheat_field", 0)
				bed := bedCells(s.cells)[10]
				gone := false
				// The chest is empty of seed once the first load is out.
				restock := func() {
					gone = true
					s.takeAll(idWheatSeeds)
					if spare {
						s.r.chestFor(s.chest)[26] = slotStack{idWheatSeeds, 42, 700}
					}
				}
				if when == "before the first click" {
					tick, waited := s.r.onTick, 0
					s.r.onTick = func() {
						tick()
						if !gone && s.w[bed] == "farmland" && s.w[above(bed)] == "air" {
							if waited++; waited == 2 {
								restock()
							}
						}
					}
				} else {
					next, swallowed := s.r.onWrite, false
					s.r.onWrite = func(pk packet.Packet) bool {
						if tx, ok := pk.(*packet.InventoryTransaction); ok && !swallowed {
							if u, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok && u.BlockPosition == bed && u.HeldItem.Stack.NetworkID == idWheatSeeds {
								swallowed = true
								return true
							}
						}
						return next(pk)
					}
					// The actuator is locked while it writes, so the seed goes at
					// the input after.
					tick := s.r.onTick
					s.r.onTick = func() {
						tick()
						if swallowed && !gone {
							restock()
						}
					}
				}
				rep := s.run(t)
				if !gone {
					t.Fatalf("%s: the seed was never taken", when)
				}
				planted := 0
				for _, c := range s.cells {
					if c.Block == "wheat" && s.w[c.Pos] == "wheat" {
						planted++
					}
				}
				left := 42 - planted
				if spare && left != 0 {
					t.Errorf("%s with more in the chest: %d left, %+v", when, left, rep)
				}
				if !spare && (left == 0 || rep.Lacking["wheat_seeds"] != left || rep.SkippedState["wheat"] != left) {
					t.Errorf("%s: %d left, %+v", when, left, rep)
				}
			})
		}
	}
}

// lay gives a site cells of its own, keeping its rig and hoe handling.
func (s *tillSite) lay(cells []BuildCell, chest ...slotStack) {
	s.cells = cells
	*s.r.chestFor(s.chest) = [27]slotStack{}
	copy(s.r.chestFor(s.chest)[:], chest)
}

// Room is judged by item: a full inventory for one thing says nothing about
// another the chest never had.
func TestBuildInSurvivalLacksWhatTheChestHasNotWhenOtherThingsDoNotFit(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := protocol.BlockPos{5, 1, 5}
	cells := []BuildCell{{Pos: bed, Block: "farmland"}, {Pos: above(bed), Block: "wheat"}}
	for x := int32(8); x < 18; x++ {
		for z := int32(5); z < 18; z++ {
			cells = append(cells, BuildCell{Pos: protocol.BlockPos{x, 1, z}, Block: "oak_log"})
		}
	}
	s.lay(cells, slotStack{idDirt, 1, 601}, slotStack{idOakLog, 64, 602}, slotStack{idOakLog, 64, 603}, slotStack{idOakLog, 2, 604}, slotStack{idWheatSeeds, 1, 605})
	// Room for one of each kind the cells take, and no hoe in the chest.
	for slot := 4; slot < inventorySlots; slot++ {
		s.r.give(slot, idCoal, 1)
	}
	rep := s.run(t)
	if s.count("oak_log") != 130 || rep.Lacking["wooden_hoe"] != 2 {
		t.Fatalf("%d logs, %+v", s.count("oak_log"), rep)
	}
}

// A bed with nothing to be set on but a chest is clicked against it, and takes
// dirt there as anywhere else.
func TestBuildInSurvivalTillsABedSetAgainstAChest(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := protocol.BlockPos{5, 2, 5}
	s.lay([]BuildCell{{Pos: bed, Block: "farmland"}, {Pos: above(bed), Block: "wheat"}},
		slotStack{idDirt, 1, 601}, slotStack{idHoe, 1, 602}, slotStack{idWheatSeeds, 1, 603})
	s.w[protocol.BlockPos{6, 2, 5}] = "chest"
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != 2 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A hoe on its last uses still has them, whatever its share of wear rounds to.
func TestBuildInSurvivalUsesAHoeToItsLast(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage int32
	}{{"wooden_hoe", 59}, {"diamond_hoe", 1561}} {
		s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
		bed := protocol.BlockPos{5, 1, 5}
		s.lay([]BuildCell{{Pos: bed, Block: "farmland"}, {Pos: above(bed), Block: "wheat"}},
			slotStack{idDirt, 1, 601}, slotStack{idWheatSeeds, 1, 603})
		s.w[bed] = "oak_planks"
		s.r.give(0, itemID(t, tc.name), 1)
		worn := instance(s.r.inv[0])
		worn.Stack.NBTData = map[string]any{"Damage": tc.damage}
		s.r.send(&packet.InventorySlot{WindowID: 0, Slot: 0, NewItem: worn})
		rep := s.run(t)
		if wrong := s.wrong(s.cells); len(wrong) > 0 || len(rep.Lacking) != 0 {
			t.Errorf("%s: wrong %v, report %+v", tc.name, wrong, rep)
		}
	}
}

// The dirt a fruit leaves under itself is a finished bed, and takes no use of
// the hoe.
func TestBuildInSurvivalKeepsNoHoeUseForBedsUnderFruit(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
	var cells []BuildCell
	for i := range int32(3) {
		at := protocol.BlockPos{5 + i, 1, 7}
		s.w[at], s.w[above(at)] = "dirt", "pumpkin"
		cells = append(cells, BuildCell{Pos: at, Block: "farmland"}, BuildCell{Pos: above(at), Block: "pumpkin"})
	}
	bed := protocol.BlockPos{5, 1, 5}
	cells = append(cells, BuildCell{Pos: bed, Block: "farmland"}, BuildCell{Pos: above(bed), Block: "wheat"})
	s.lay(cells, slotStack{idDirt, 1, 601}, slotStack{idWheatSeeds, 1, 603})
	s.w[bed] = "oak_planks"
	s.wornHoe(3)
	rep := s.run(t)
	if wrong := s.wrong(s.cells[6:]); len(wrong) > 0 || len(rep.Lacking) != 0 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}
