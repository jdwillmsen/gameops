package skill

import (
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

var farms = []string{"wheat_field", "carrot_field", "pumpkin_melon", "auto_crop_farm"}

// farmCells is a library farm as a task stamps it.
func farmCells(t *testing.T, name string, rotation int) []BuildCell {
	t.Helper()
	bp, err := blueprint.LoadFS(blueprints.Files, name+".json")
	if err != nil {
		t.Fatal(err)
	}
	return BlueprintCells(bp, protocol.BlockPos{5, 1, 5}, rotation)
}

type farmSite struct {
	r     *rig
	w     simWorld
	cw    clickWorld
	order []protocol.BlockPos
	// after runs once a block is down.
	after func(protocol.BlockPos)
}

func newFarmSite(t *testing.T, cells []BuildCell) *farmSite {
	t.Helper()
	w := flatWorld(22)
	w.fill("air", 0, 1, 0, 21, 6, 21)
	s := &farmSite{w: w, cw: clickWorld{w, map[protocol.BlockPos]map[string]any{}}}
	s.r = creativeRig(t, w, 1, 1, 1)
	s.r.alsoPlaces = map[int32]string{idOakLog: "oak_log", idWheatSeeds: "wheat_seeds"}
	s.r.goCreative()
	readBack(s.r, s.cw, w, cells, func(BuildCell) {})
	read := s.r.onPlaced
	s.r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		s.order = append(s.order, at)
		read(u, at, yaw)
		// Poured water reads back as a source.
		if w[at] == "water" {
			s.cw.states[at] = map[string]any{"liquid_depth": int32(0)}
		}
		if s.after != nil {
			s.after(at)
		}
	}
	next := s.r.onWrite
	s.r.onWrite = func(pk packet.Packet) bool {
		p, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return next(pk)
		}
		u, ok := p.TransactionData.(*protocol.UseItemTransactionData)
		if !ok || u.HeldItem.Stack.NetworkID != idHoe {
			return next(pk)
		}
		if held := s.r.inv[u.HotBarSlot]; held.item != idHoe || u.HeldItem.StackNetworkID != held.id || int(u.HeldItem.Stack.Count) != held.count {
			return true
		}
		if at := u.BlockPosition; u.BlockFace == 1 && (w[at] == "dirt" || w[at] == "grass_block") && w[above(at)] == "air" {
			w[at] = "farmland"
		}
		return true
	}
	return s
}

func (s *farmSite) build(t *testing.T, cells []BuildCell) BuildReport {
	t.Helper()
	b := NewBuild(s.cw, s.r.self, BuildSpec{Cells: cells}, WithScaffold(record(t)))
	if st, err := s.r.run(b, 60000); st != Done || err != nil {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
	return b.Report()
}

func (s *farmSite) wrong(cells []BuildCell) map[string]int {
	out := map[string]int{}
	for _, c := range cells {
		if s.w[c.Pos] != c.Block {
			out[c.Block+" is "+s.w[c.Pos]]++
		}
	}
	return out
}

func TestBuildLaysTheLibraryFarms(t *testing.T) {
	for _, name := range farms {
		t.Run(name, func(t *testing.T) {
			// Turned 0, the automatic farm's dispenser has nothing to be
			// clicked against, farm or no farm.
			cells := farmCells(t, name, 90)
			s := newFarmSite(t, cells)
			rep := s.build(t, cells)
			// The automatic farm's channel ends at the edge of its plan, so
			// its water stays unpoured.
			dry := 0
			if name == "auto_crop_farm" {
				dry = 1
			}
			if wrong := s.wrong(cells); len(wrong) != dry || rep.Uncontained != dry || rep.Placed != rep.Total-dry {
				t.Fatalf("wrong %v, report %+v", wrong, rep)
			}
			// A bed needs its water before it can be left bare, and a crop
			// needs its bed.
			kind := map[protocol.BlockPos]string{}
			for _, c := range cells {
				kind[c.Pos] = c.Block
			}
			var last, firstCrop = -1, len(s.order)
			for i, p := range s.order {
				switch block := kind[p]; {
				case block == "farmland" || block == "water":
					last = i
				case blueprint.Crop(block):
					firstCrop = min(firstCrop, i)
				}
			}
			if firstCrop < last {
				t.Errorf("a crop went in at %d, before the last bed or water at %d", firstCrop, last)
			}
			again := s.build(t, cells)
			if again.Placed != 0 || again.Cleared != 0 || again.AlreadyCorrect != again.Total-dry {
				t.Errorf("a finished farm was worked again: %+v", again)
			}
		})
	}
}

// Dry soil turns back to dirt before its water is there, bare or about to be
// planted.
func TestBuildRelaysABedThatDried(t *testing.T) {
	cells := farmCells(t, "pumpkin_melon", 0)
	s := newFarmSite(t, cells)
	planted := map[protocol.BlockPos]bool{}
	for _, c := range cells {
		if blueprint.Crop(c.Block) {
			planted[protocol.BlockPos{c.Pos.X(), c.Pos.Y() - 1, c.Pos.Z()}] = true
		}
	}
	var bare, sown *protocol.BlockPos
	for _, c := range cells {
		switch {
		case c.Block != "farmland":
		case planted[c.Pos] && sown == nil:
			sown = &c.Pos
		case !planted[c.Pos] && bare == nil:
			bare = &c.Pos
		}
	}
	poured := false
	s.after = func(at protocol.BlockPos) {
		if !poured && s.w[at] == "water" {
			poured = true
			s.w[*bare], s.w[*sown] = "dirt", "dirt"
		}
	}
	rep := s.build(t, cells)
	// The bare one is beside the channel, so it is tilled where it stands.
	if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A bed that turns while the crops go in is laid again before its own is
// planted.
func TestBuildRelaysABedBeforePlantingIt(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	var lost protocol.BlockPos
	s.after = func(at protocol.BlockPos) {
		if (lost != protocol.BlockPos{}) || s.w[at] != "wheat" {
			return
		}
		for _, c := range slices.Backward(cells) {
			if c.Block == "farmland" && s.w[protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}] == "air" {
				lost = c.Pos
				s.w[lost] = "dirt"
				return
			}
		}
	}
	rep := s.build(t, cells)
	if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A stem's fruit turns the soil it lands on to dirt: the farm is working, and
// there is nothing to lay there.
func TestBuildLeavesTheSoilUnderAFruit(t *testing.T) {
	cells := farmCells(t, "pumpkin_melon", 0)
	s := newFarmSite(t, cells)
	s.build(t, cells)
	covered := 0
	for _, c := range cells {
		over := protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}
		if c.Block == "farmland" && s.w[over] == "air" && covered < 2 {
			s.w[c.Pos], s.w[over] = "dirt", []string{"pumpkin", "melon_block"}[covered]
			covered++
		}
	}
	rep := s.build(t, cells)
	if rep.Placed != 0 || rep.Cleared != 0 || rep.AlreadyCorrect != rep.Total {
		t.Fatalf("covered %d, report %+v", covered, rep)
	}
}

// Farmland is tilled, not carried: with no chest to take a hoe, soil and seed
// from, only a creative unit lays a farm.
func TestBuildDryRunCountsAFarmAUnitCanMake(t *testing.T) {
	chest := protocol.BlockPos{0, 1, 0}
	for _, materials := range []*protocol.BlockPos{nil, &chest} {
		w := flatWorld(22)
		w.fill("air", 0, 1, 0, 21, 6, 21)
		cells := farmCells(t, "wheat_field", 0)
		r := newRig(t, w, feetAt(1, 1, 1))
		b := NewBuild(clickWorld{w, map[protocol.BlockPos]map[string]any{}}, r.self, BuildSpec{Cells: cells, DryRun: true, Materials: materials})
		if st, err := r.run(b, 10); st != Done || err != nil {
			t.Fatalf("%v, %v", st, err)
		}
		rep, skipped := b.Report(), 42
		if materials != nil {
			skipped = 0
		}
		if rep.SkippedState["farmland"] != skipped || rep.SkippedState["wheat"] != skipped || rep.ToPlace != rep.Total-sum(rep.SkippedState)-sum(rep.SkippedItem) {
			t.Fatalf("chest %v: report %+v", materials != nil, rep)
		}
	}
}

// refuse turns the bed to dirt as a seed is clicked onto it, the first few
// times, so the server turns the seed down.
func (s *farmSite) refuse(bed protocol.BlockPos, times int) {
	next := s.r.onWrite
	s.r.onWrite = func(pk packet.Packet) bool {
		if p, ok := pk.(*packet.InventoryTransaction); ok && times > 0 {
			if u, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok &&
				u.BlockPosition == bed && u.HeldItem.Stack.NetworkID == idWheatSeeds && s.w[bed] == "farmland" {
				times--
				s.w[bed] = "dirt"
			}
		}
		return next(pk)
	}
}

func TestBuildRelaysABedThatTurnsUnderTheSeedClick(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	s.refuse(bedCells(cells)[10], 1)
	rep := s.build(t, cells)
	if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

func TestBuildGivesUpABedThatWillNotStay(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	bed := bedCells(cells)[10]
	s.refuse(bed, 1000)
	rep := s.build(t, cells)
	if s.w[bed] != "dirt" || rep.Cleared != maxClears || rep.Placed != rep.Total-2 ||
		rep.SkippedState["farmland"] != 1 || rep.SkippedState["wheat"] != 1 {
		t.Fatalf("bed %s, report %+v", s.w[bed], rep)
	}
}

func TestBuildLaysAgainABedTrampledAfterItsCrop(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	bed := bedCells(cells)[0]
	sown := 0
	s.after = func(at protocol.BlockPos) {
		if s.w[at] != "wheat" {
			return
		}
		if sown++; sown == 42 {
			s.w[bed], s.w[above(bed)] = "dirt", "air"
		}
	}
	rep := s.build(t, cells)
	if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A crop that stood before the build began is planted like any other when it is
// lost, also when its bed turns under the seed.
func TestBuildPlantsAgainACropThatAlreadyStood(t *testing.T) {
	for _, dries := range []bool{false, true} {
		cells := farmCells(t, "wheat_field", 0)
		s := newFarmSite(t, cells)
		s.build(t, cells)
		bed := bedCells(cells)[10]
		torch := cells[slices.IndexFunc(cells, func(c BuildCell) bool { return c.Block == "torch" })]
		s.w[torch.Pos] = "air"
		trampled := false
		s.after = func(protocol.BlockPos) {
			if !trampled {
				trampled = true
				s.w[above(bed)] = "air"
				if dries {
					s.w[bed] = "dirt"
				}
			}
		}
		s.refuse(bed, 1)
		rep := s.build(t, cells)
		cleared := 1
		if dries {
			cleared = 2
		}
		if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed+rep.AlreadyCorrect != rep.Total || rep.Cleared != cleared {
			t.Errorf("bed dried too: %v: wrong %v, report %+v", dries, wrong, rep)
		}
	}
}

// A bed found laid when its turn comes is watched like one the unit laid.
func TestBuildWatchesABedSomeoneElseLaid(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	beds := bedCells(cells)
	bed := beds[len(beds)-1]
	poured := false
	s.after = func(at protocol.BlockPos) {
		switch {
		case len(s.order) == 1:
			s.w[bed] = "farmland"
		case !poured && s.w[at] == "water":
			poured = true
			s.w[bed] = "dirt"
		}
	}
	rep := s.build(t, cells)
	if wrong := s.wrong(cells); len(wrong) > 0 || rep.Placed != rep.Total || rep.Cleared != 1 {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}

// A bed out of sight is not taken for one that is gone.
func TestBuildKeepsABedItCannotSee(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	bed := bedCells(cells)[0]
	sown := 0
	s.after = func(at protocol.BlockPos) {
		if s.w[at] != "wheat" {
			return
		}
		if sown++; sown == 42 {
			delete(s.w, bed)
		}
	}
	rep := s.build(t, cells)
	if rep.Placed != rep.Total || rep.Cleared != 0 {
		t.Fatalf("report %+v", rep)
	}
}

func TestBuildPoursFarmWaterFromDryGround(t *testing.T) {
	for _, name := range farms[:3] {
		for _, rotation := range []int{0, 90, 180, 270} {
			cells := farmCells(t, name, rotation)
			s := newFarmSite(t, cells)
			pours := watchPours(t, s.r, s.w, cells)
			s.build(t, cells)
			if *pours != 7 {
				t.Errorf("%s turned %d: %d pours", name, rotation, *pours)
			}
		}
	}
}

func bedCells(cells []BuildCell) []protocol.BlockPos {
	var out []protocol.BlockPos
	for _, c := range cells {
		if c.Block == "farmland" {
			out = append(out, c.Pos)
		}
	}
	return out
}

func above(p protocol.BlockPos) protocol.BlockPos {
	return protocol.BlockPos{p.X(), p.Y() + 1, p.Z()}
}

// standingFarm is a wheat field already in the world, beside a chest of
// torches, with a unit outside creative mode to work on it and one torch gone.
func standingFarm(t *testing.T) (*farmSite, []BuildCell, *Build) {
	t.Helper()
	cells := farmCells(t, "wheat_field", 0)
	w := flatWorld(22)
	w.fill("air", 0, 1, 0, 21, 6, 21)
	s := &farmSite{w: w, cw: clickWorld{w, map[protocol.BlockPos]map[string]any{}}}
	torch := false
	for _, c := range cells {
		if c.Block == "torch" && !torch {
			torch = true
			continue
		}
		w[c.Pos] = c.Block
		switch c.Block {
		case "torch":
			s.cw.states[c.Pos] = c.States
		case "water":
			s.cw.states[c.Pos] = map[string]any{"liquid_depth": int32(0)}
		}
	}
	// The farm covers the usual chest's cell.
	chest := protocol.BlockPos{2, 1, 8}
	w[chest] = "chest"
	s.r = newRig(t, w, feetAt(1, 1, 1))
	s.r.chestFor(chest)[0] = slotStack{idTorch, 4, 501}
	readBack(s.r, s.cw, w, cells, func(BuildCell) {})
	return s, cells, NewBuild(s.cw, s.r.self, BuildSpec{Cells: cells, Materials: &chest})
}

func TestBuildInSurvivalLeavesABedThatDriesMidBuild(t *testing.T) {
	s, cells, b := standingFarm(t)
	bed := bedCells(cells)[5]
	s.w[above(bed)] = "air"
	read := s.r.onPlaced
	s.r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		read(u, at, yaw)
		s.w[bed] = "dirt"
	}
	st, err := s.r.run(b, 8000)
	rep := b.Report()
	if st != Done || err != nil || s.w[bed] != "dirt" || rep.Cleared != 0 || rep.Placed != 1 ||
		rep.AlreadyCorrect != rep.Total-3 || rep.SkippedState["farmland"] != 1 || rep.SkippedState["wheat"] != 1 {
		t.Fatalf("%v, %v, bed %s, report %+v", st, err, s.w[bed], rep)
	}
}

func TestBuildInSurvivalBreaksNothingItCannotLayAgain(t *testing.T) {
	s, cells, b := standingFarm(t)
	beds := bedCells(cells)
	for _, bed := range beds[:2] {
		s.w[bed], s.w[above(bed)] = "dirt", "air"
	}
	// A crop just sown is as good as a ripe one.
	s.cw.states[above(beds[2])] = map[string]any{"growth": int32(0)}
	st, err := s.r.run(b, 8000)
	rep := b.Report()
	if st != Done || err != nil || s.w[beds[0]] != "dirt" || s.w[beds[1]] != "dirt" || rep.Cleared != 0 || rep.Placed != 1 ||
		rep.AlreadyCorrect != rep.Total-5 || rep.SkippedState["farmland"] != 2 || rep.SkippedState["wheat"] != 2 {
		t.Fatalf("%v, %v, report %+v", st, err, rep)
	}
}
