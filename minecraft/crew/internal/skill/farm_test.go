package skill

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape/blocktable"
)

const (
	idWheat int32 = 900 + iota
	idWheatSeeds
)

func init() {
	itemTable = append(itemTable,
		protocol.ItemEntry{Name: "minecraft:wheat", RuntimeID: int16(idWheat)},
		protocol.ItemEntry{Name: "minecraft:wheat_seeds", RuntimeID: int16(idWheatSeeds)})
}

// farmSim is a flat world with a strip of farmland, and a server that drops
// wheat from a broken crop and accepts seed sown on farmland.
type farmSim struct {
	r     *rig
	w     statedWorld
	seen  int
	sown  []protocol.BlockPos
	plant []packet.Packet
	// breaking is the cell whose break was started and never aborted. The
	// server holds it open, and destroys whatever turns up there.
	breaking *protocol.BlockPos
	// seedless is a cell whose crop drops no seed, and whose neighbour may
	// drop the seed for both.
	seedless *protocol.BlockPos
	// noSeeds has no crop drop anything that sows it.
	noSeeds bool
	// grows and seed are the crop the server grows and what it takes.
	grows string
	seed  int32
	// refuse makes the server ignore every seed, after running it on the cell.
	refuse func(at protocol.BlockPos)
}

var farmPlot = Area{Min: protocol.BlockPos{8, 1, 9}, Max: protocol.BlockPos{13, 1, 11}}

func newFarmSim(t *testing.T) *farmSim {
	t.Helper()
	old := shape.Fallback
	shape.Fallback = blocktable.Boxes
	t.Cleanup(func() { shape.Fallback = old })
	w := newStated(24)
	for x := int32(0); x < 24; x++ {
		for z := int32(0); z < 24; z++ {
			w.put(x, -1, z, "dirt", nil)
		}
	}
	for x := int32(8); x <= 13; x++ {
		for z := int32(9); z <= 11; z++ {
			w.put(x, 0, z, "farmland", nil)
		}
	}
	r := rigOn(t, w, feetAt(3, 1, 10))
	r.Actuator.ItemNames(itemTable)
	f := &farmSim{r: r, w: w, grows: "wheat", seed: idWheatSeeds}
	r.onWrite = func(pk packet.Packet) bool {
		if in, ok := pk.(*packet.PlayerAuthInput); ok {
			acts, _ := in.BlockActions.Value()
			for _, a := range acts {
				switch a.Action {
				case protocol.PlayerActionStartBreak:
					at := a.BlockPos
					f.breaking = &at
				case protocol.PlayerActionAbortBreak:
					f.breaking = nil
				}
			}
		}
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return false
		}
		u, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
		if !ok || w.simWorld[u.BlockPosition] != "farmland" {
			return false
		}
		f.plant = append(f.plant, pk)
		return true
	}
	r.onTick = f.tick
	return f
}

func (f *farmSim) crop(x, z int32, growth int32) {
	f.w.put(x, 1, z, "wheat", map[string]any{"growth": growth})
}

// fill plants young wheat in every empty cell of the plot.
func (f *farmSim) fill() {
	for x := farmPlot.Min.X(); x <= farmPlot.Max.X(); x++ {
		for z := farmPlot.Min.Z(); z <= farmPlot.Max.Z(); z++ {
			if f.w.simWorld[protocol.BlockPos{x, 1, z}] == "air" {
				f.crop(x, z, 0)
			}
		}
	}
}

func (f *farmSim) tick() {
	for ; f.seen < len(f.r.cleared); f.seen++ {
		c := f.r.cleared[f.seen]
		at := centre(c)
		at[1] = float32(c.Y())
		f.r.drops = append(f.r.drops, drop{at: at, item: idWheat})
		if f.noSeeds || f.seedless != nil && *f.seedless == c {
			continue
		}
		f.r.drops = append(f.r.drops, drop{at: at, item: idWheatSeeds})
		if f.seedless != nil {
			f.r.drops = append(f.r.drops, drop{at: at, item: idWheatSeeds})
		}
	}
	for _, pk := range f.plant {
		u := pk.(*packet.InventoryTransaction).TransactionData.(*protocol.UseItemTransactionData)
		at := protocol.BlockPos{u.BlockPosition.X(), u.BlockPosition.Y() + 1, u.BlockPosition.Z()}
		stack := &f.r.inv[u.HotBarSlot]
		feet := f.r.Actuator.Pose().Feet
		if f.refuse != nil {
			f.refuse(at)
			continue
		}
		own := math.Abs(float64(feet.X()-float32(at.X())-0.5)) < 0.8 && math.Abs(float64(feet.Z()-float32(at.Z())-0.5)) < 0.8
		if own || stack.item != f.seed || stack.count == 0 || f.w.simWorld[at] != "air" {
			continue
		}
		f.w.put(at.X(), at.Y(), at.Z(), f.grows, map[string]any{"growth": int32(0)})
		f.sown = append(f.sown, at)
		if f.breaking != nil && *f.breaking == at {
			f.w.put(at.X(), at.Y(), at.Z(), "air", nil)
		}
		stack.count--
		f.r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(u.HotBarSlot), NewItem: instance(*stack)})
	}
	f.plant = nil
}

func (f *farmSim) skill() Skill { return NewFarm(f.w, f.r.self, farmPlot, "") }

func report(s Skill) string {
	text, _ := s.(Reporter).Report()
	return text
}

func TestFarmHarvestsOnlyRipeCropsInThePlotAndReplants(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.crop(12, 11, 7)
	f.crop(10, 10, 6) // still growing
	f.w.put(14, 0, 10, "farmland", nil)
	f.crop(14, 10, 7) // ripe, outside the plot
	f.fill()
	f.r.give(0, idWheatSeeds, 4)
	s := f.skill()
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(f.r.cleared) != 2 || len(f.sown) != 2 {
		t.Fatalf("broke %v, sowed %v, want the two ripe cells of the plot", f.r.cleared, f.sown)
	}
	for _, c := range []protocol.BlockPos{{10, 1, 10}, {14, 1, 10}} {
		if f.w.simWorld[c] != "wheat" {
			t.Errorf("%v was touched: %q", c, f.w.simWorld[c])
		}
	}
	if got := f.r.have("wheat"); got != 2 {
		t.Errorf("wheat = %d, want 2", got)
	}
	if got := report(s); got != "harvested 2, replanted 2" {
		t.Errorf("report = %q", got)
	}
	if f.r.jumps != 0 {
		t.Errorf("the unit jumped %d times on a farm", f.r.jumps)
	}
}

func TestFarmPicksUpSeedsOnLevelField(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	s := f.skill()
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(f.sown) != 1 || f.r.have("wheat_seeds") != 0 {
		t.Fatalf("sowed %v, seeds %d, want the dropped seed picked up and replanted", f.sown, f.r.have("wheat_seeds"))
	}
}

func TestFarmWalksIntoAWideLevelField(t *testing.T) {
	f := newFarmSim(t)
	plot := Area{Min: protocol.BlockPos{8, 1, 8}, Max: protocol.BlockPos{24, 1, 24}}
	for x := plot.Min.X(); x <= plot.Max.X(); x++ {
		for z := plot.Min.Z(); z <= plot.Max.Z(); z++ {
			f.w.put(x, 0, z, "farmland", nil)
			f.w.put(x, 1, z, "air", nil)
		}
	}
	for _, c := range [][2]int32{{15, 16}, {17, 16}, {16, 14}, {16, 18}} {
		f.crop(c[0], c[1], 7)
	}
	f.r.give(0, idWheatSeeds, 8)
	s := NewFarm(f.w, f.r.self, plot, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %q", st, err, report(s))
	}
	if len(f.r.cleared) != 4 || len(f.sown) != 4 || f.r.jumps != 0 {
		t.Fatalf("broke %d, sowed %d, jumped %d, want 4 crops in the middle harvested and replanted without a jump", len(f.r.cleared), len(f.sown), f.r.jumps)
	}
}

func TestFarmHarvestsAndReplantsRaisedPlot(t *testing.T) {
	f := newFarmSim(t)
	plot := Area{Min: protocol.BlockPos{8, 2, 9}, Max: protocol.BlockPos{13, 2, 11}}
	for x := plot.Min.X(); x <= plot.Max.X(); x++ {
		for z := plot.Min.Z(); z <= plot.Max.Z(); z++ {
			f.w.put(x, 0, z, "dirt", nil)
			f.w.put(x, 1, z, "farmland", nil)
		}
	}
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(3, 1, 10), OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(itemTable)
	f.w.put(9, 2, 10, "wheat", map[string]any{"growth": int32(7)})
	f.r.give(0, idWheatSeeds, 1)
	s := NewFarm(f.w, f.r.self, plot, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(f.r.cleared) != 1 || len(f.sown) != 1 {
		t.Fatalf("broke %v, sowed %v, report %q, seeds %d, pose %+v, last error %v, want the raised crop harvested and replanted", f.r.cleared, f.sown, report(s), f.r.have("wheat_seeds"), f.r.Pose(), s.(*Farm).lastErr)
	}
	if f.r.jumps != 0 {
		t.Fatalf("jumped %d times while working above farmland", f.r.jumps)
	}
}

func TestFarmRaisedPlotOutOfReachFailsWithoutTrampling(t *testing.T) {
	f := newFarmSim(t)
	plot := Area{Min: protocol.BlockPos{8, 2, 8}, Max: protocol.BlockPos{24, 2, 24}}
	for x := plot.Min.X(); x <= plot.Max.X(); x++ {
		for z := plot.Min.Z(); z <= plot.Max.Z(); z++ {
			f.w.put(x, 0, z, "dirt", nil)
			f.w.put(x, 1, z, "farmland", nil)
		}
	}
	f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(3, 1, 10), OnGround: true}, path.NewSolid(f.w))
	f.r.Actuator.ItemNames(itemTable)
	f.w.put(16, 2, 16, "wheat", map[string]any{"growth": int32(7)})
	s := NewFarm(f.w, f.r.self, plot, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 4000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "cannot reach crop without trampling farmland") {
		t.Fatalf("status %v, err %v, report %q, last %v, want a no-trampling reach error", st, err, report(s), s.(*Farm).lastErr)
	}
	if len(f.r.cleared) != 0 || f.r.jumps != 0 {
		t.Fatalf("broke %v and jumped %d times, want no crop touched", f.r.cleared, f.r.jumps)
	}
}

func TestFarmReachesALevelFieldFromLowerGround(t *testing.T) {
	f := newFarmSim(t)
	plot := Area{Min: protocol.BlockPos{9, 2, 4}, Max: protocol.BlockPos{21, 2, 20}}
	for x := int32(6); x < 24; x++ {
		for z := int32(0); z < 24; z++ {
			soil := "dirt"
			if x >= plot.Min.X() && x <= plot.Max.X() && z >= plot.Min.Z() && z <= plot.Max.Z() {
				soil = "farmland"
			}
			f.w.put(x, 0, z, "dirt", nil)
			f.w.put(x, 1, z, soil, nil)
		}
	}
	f.w.put(15, 2, 12, "wheat", map[string]any{"growth": int32(7)})
	f.r.give(0, idWheatSeeds, 1)
	s := NewFarm(f.w, f.r.self, plot, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(f.r.cleared) != 1 || len(f.sown) != 1 {
		t.Fatalf("broke %v, sowed %v, want the crop in the middle harvested and replanted", f.r.cleared, f.sown)
	}
}

func TestFarmHarvestsEveryCropOfARaisedPlotInReach(t *testing.T) {
	f := newFarmSim(t)
	plot := Area{Min: protocol.BlockPos{8, 2, 9}, Max: protocol.BlockPos{13, 2, 11}}
	for x := plot.Min.X(); x <= plot.Max.X(); x++ {
		for z := plot.Min.Z(); z <= plot.Max.Z(); z++ {
			f.w.put(x, 0, z, "dirt", nil)
			f.w.put(x, 1, z, "farmland", nil)
			f.w.put(x, 2, z, "wheat", map[string]any{"growth": int32(7)})
		}
	}
	f.r.give(0, idWheatSeeds, 32)
	s := NewFarm(f.w, f.r.self, plot, "")
	if err := s.Ready(f.r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := f.r.run(s, 8000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %q", st, err, report(s))
	}
	if len(f.r.cleared) != 18 || len(f.sown) != 18 || f.r.jumps != 0 {
		t.Fatalf("broke %d, sowed %d, jumped %d, want all 18 harvested and replanted without a jump", len(f.r.cleared), len(f.sown), f.r.jumps)
	}
}

func TestFarmResumedAfterTheCutStillReplants(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.r.give(0, idWheatSeeds, 1)
	s := f.skill()
	for i := 0; s.(*Farm).phase != fmPickup; i++ {
		if st, err := s.Step(t.Context(), f.r); st != Running || i > 2000 {
			t.Fatalf("status %v, err %v", st, err)
		}
	}
	s.(Resumer).Resume()
	st, err := f.r.run(s, 4000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(f.sown) != 1 {
		t.Fatalf("sown %v, want the cut cell", f.sown)
	}
}

func TestFarmRefusesAPlotItCouldDropInto(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.w.put(7, 1, 10, "dirt", nil) // a ledge beside the plot
	err := f.skill().Ready(f.r.self())
	if err == nil || !strings.Contains(err.Error(), "raised edge") {
		t.Fatalf("err = %v, want a raised edge", err)
	}
}

func TestSoftStepDoesNotJumpBesideFarmland(t *testing.T) {
	f := newFarmSim(t)
	for _, c := range []struct {
		x     float32
		jumps int
	}{{3, 1}, {7, 0}, {9, 0}} {
		before := f.r.jumps
		f.r.Actuator = act.New(f.r, 1, act.Pose{Feet: feetAt(c.x, 1, 10), OnGround: true}, path.NewSolid(f.w))
		f.r.lastTick = 0
		if err := (softStep{Actuator: f.r, world: f.w}).Tick(act.Input{Jump: true}); err != nil {
			t.Fatal(err)
		}
		if got := f.r.jumps - before; got != c.jumps {
			t.Errorf("at x=%v: %d jumps, want %d", c.x, got, c.jumps)
		}
	}
}

func TestFarmStoreKeepsTheSeedReserve(t *testing.T) {
	var sn belief.Snapshot
	sn.Inventory = []belief.Item{
		{Slot: 0, Name: "wheat", Count: 20}, {Slot: 1, Name: "wheat_seeds", Count: 40},
		{Slot: 2, Name: "carrot", Count: 10}, {Slot: 3, Name: "iron_ingot", Count: 5},
	}
	s := &FarmStore{self: func() belief.Snapshot { return sn }}
	var got []string
	for _, d := range s.surplus(sn) {
		dep := d.(*Deposit)
		got = append(got, fmt.Sprintf("%s:%d", dep.item, dep.qty))
	}
	if want := "wheat:20 wheat_seeds:24"; strings.Join(got, " ") != want {
		t.Errorf("deposits = %v, want %s", got, want)
	}
}

// step ticks the skill until the unit is at the point the caller wants to
// interrupt it.
func (f *farmSim) stepUntil(t *testing.T, s Skill, want func(*Farm) bool) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		if want(s.(*Farm)) {
			return
		}
		if st, err := s.Step(context.Background(), f.r); st != Running {
			t.Fatalf("finished early: %v %v", st, err)
		}
	}
	t.Fatal("never got there")
}

func breakingNow(f *Farm) bool { return f.phase == fmBreak && f.waited > 0 }

func (f *farmSim) finish(t *testing.T, s Skill) {
	t.Helper()
	if st, err := f.r.run(s, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestFarmSowsBareFarmlandOfAnEarlierRun(t *testing.T) {
	f := newFarmSim(t)
	f.fill()
	at := protocol.BlockPos{10, 1, 10}
	f.w.put(at.X(), at.Y(), at.Z(), "air", nil)
	f.r.give(0, idWheatSeeds, 8)
	unnamed := f.skill()
	f.finish(t, unnamed)
	if f.w.simWorld[at] != "air" || report(unnamed) != "harvested 0, replanted 0, left 1 bare" {
		t.Fatalf("an unnamed crop was guessed: %q, %q", f.w.simWorld[at], report(unnamed))
	}
	s := NewFarm(f.w, f.r.self, farmPlot, "wheat")
	f.finish(t, s)
	if f.w.simWorld[at] != "wheat" {
		t.Fatalf("bare cell between wheat = %q, sown %v, %q", f.w.simWorld[at], f.sown, report(s))
	}
	if f.w.simWorld[protocol.BlockPos{9, 1, 10}] != "wheat" || len(f.r.cleared) != 0 {
		t.Errorf("broke %v", f.r.cleared)
	}
}

// A cell cut with no seed to hand is sown once a later harvest brings one,
// with the crop it was growing: the task names none.
func TestFarmSowsACutCellWithTheCropItRemembers(t *testing.T) {
	f := newFarmSim(t)
	first := protocol.BlockPos{9, 1, 9}
	f.seedless = &first
	f.crop(9, 9, 7)
	f.crop(12, 11, 7)
	f.fill()
	s := f.skill()
	f.finish(t, s)
	if f.w.simWorld[first] != "wheat" {
		t.Fatalf("cut cell = %q, sown %v, %q", f.w.simWorld[first], f.sown, report(s))
	}
	if len(f.sown) != 2 || f.sown[1] != first {
		t.Errorf("sown %v, want the seedless cell last", f.sown)
	}
}

func TestFarmStopAbortsTheOpenBreak(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.fill()
	f.r.give(0, idWheatSeeds, 4)
	s := f.skill()
	f.stepUntil(t, s, breakingNow)
	s.(Stopper).Stop(f.r)
	if f.breaking != nil {
		t.Errorf("break at %v left open", *f.breaking)
	}
}

func TestFarmResumedAfterTheStartOfABreakStillReplants(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.fill()
	f.r.give(0, idWheatSeeds, 4)
	s := f.skill()
	f.stepUntil(t, s, breakingNow)
	s.(Stopper).Stop(f.r)
	for i := 0; i < 80; i++ {
		p := f.r.Actuator.Pose()
		if err := f.r.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
			t.Fatal(err)
		}
	}
	s.(Resumer).Resume()
	f.finish(t, s)
	if got := report(s); got != "harvested 1, replanted 1" {
		t.Errorf("report = %q", got)
	}
	if f.w.simWorld[protocol.BlockPos{9, 1, 10}] != "wheat" {
		t.Error("the cell was left bare")
	}
}

// The break finished while the unit was away: the harvest still counts and the
// cell is still owed its seed.
func TestFarmResumedAfterTheBreakLandedStillReplants(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.fill()
	f.r.give(0, idWheatSeeds, 4)
	s := f.skill()
	f.stepUntil(t, s, breakingNow)
	s.(Stopper).Stop(f.r)
	at := protocol.BlockPos{9, 1, 10}
	f.w.put(at.X(), at.Y(), at.Z(), "air", nil)
	s.(Resumer).Resume()
	f.finish(t, s)
	if got := report(s); got != "harvested 1, replanted 1" {
		t.Errorf("report = %q", got)
	}
}

func TestFarmAbortsABreakThatNeverLands(t *testing.T) {
	f := newFarmSim(t)
	f.crop(9, 10, 7)
	f.fill()
	f.r.give(0, idWheatSeeds, 4)
	f.r.stallBreaks = true
	s := f.skill()
	f.stepUntil(t, s, breakingNow)
	f.stepUntil(t, s, func(farm *Farm) bool { return farm.phase != fmBreak })
	if f.breaking != nil {
		t.Errorf("break at %v left open", *f.breaking)
	}
}

func TestFarmCountsEveryCutCellItDidNotReplant(t *testing.T) {
	cases := map[string]func(*farmSim, protocol.BlockPos){
		"soil still farmland": func(*farmSim, protocol.BlockPos) {},
		"soil turned to dirt": func(f *farmSim, at protocol.BlockPos) { f.w.put(at.X(), at.Y()-1, at.Z(), "dirt", nil) },
		"unreadable cell":     func(f *farmSim, at protocol.BlockPos) { delete(f.w.simWorld, at) },
	}
	for name, after := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFarmSim(t)
			f.crop(9, 10, 7)
			f.crop(12, 11, 7)
			f.fill()
			f.r.give(0, idWheatSeeds, 4)
			refused := protocol.BlockPos{9, 1, 10}
			f.refuse = func(at protocol.BlockPos) {
				if at == refused {
					after(f, at)
					return
				}
				f.crop(at.X(), at.Z(), 0)
			}
			s := f.skill()
			f.finish(t, s)
			want := "harvested 2, replanted 1, left 1 bare"
			if name == "soil turned to dirt" {
				want += " (1 turned to dirt and the unit has no hoe)"
			}
			if got := report(s); got != want {
				t.Errorf("report = %q", got)
			}
		})
	}
}
