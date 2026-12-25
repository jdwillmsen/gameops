package skill

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// quarry is a dirt platform with 18 stone in a 3x3x2 block.
func quarry() simWorld {
	w := flatWorld(20)
	w.fill("stone", 9, 1, 9, 11, 2, 11)
	return w
}

func withPickaxe(r *rig) *rig {
	r.give(0, idWoodenPick, 1)
	return r
}

func TestMineBlockCollectsSixteenCobblestone(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 16, 0)
	if err := m.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := r.run(m, 1500)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("cobblestone"); got != 16 {
		t.Errorf("cobblestone = %d, want 16", got)
	}
	if got := w.count("stone"); got != 2 {
		t.Errorf("stone left = %d, want 2", got)
	}
	if r.held != 0 {
		t.Errorf("held slot = %d, want the pickaxe in 0", r.held)
	}
}

func TestMineBlockCountsFromInventoryAndGivesUp(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.refusePickups = true
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 16, 0)
	st, err := r.run(m, 1500)
	if st != Failed || err == nil || err.Error() != "no pickup after 3 breaks" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.breaks != 3 {
		t.Errorf("broke %d blocks, want it to stop at 3", r.breaks)
	}
	if r.aborts != 0 {
		t.Errorf("aborts = %d: every block had already broken, so there was nothing to abort", r.aborts)
	}
}

func TestMineBlockAbortsABreakThatNeverFinishes(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.stallBreaks = true
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 4, 0)
	st, err := r.run(m, 800)
	if st != Failed || err == nil || err.Error() != "block did not break" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.aborts != 1 || r.breaking != nil {
		t.Errorf("aborts = %d, session = %v; want the live break aborted", r.aborts, r.breaking)
	}
}

func TestMineBlockPropagatesAWriteErrorMidWalk(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.failWriteAt = 5
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 4, 0)
	st, err := r.run(m, 800)
	if st != Failed || !errors.Is(err, errWire) {
		t.Fatalf("status %v, err %v; want the transport error", st, err)
	}
}

func TestMineBlockStartsFromWhatIsAlreadyHeld(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.give(1, idCobblestone, 40)
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 3, 0)
	if st, err := r.run(m, 800); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("cobblestone"); got != 43 {
		t.Errorf("cobblestone = %d, want 43", got)
	}
}

func TestMineBlockFailsWithNoReachableSource(t *testing.T) {
	w := flatWorld(6)
	w.platform(30, 33, 0, 3)
	w.fill("stone", 31, 1, 1, 32, 2, 2)
	r := withPickaxe(newRig(t, w, feetAt(1, 1, 1)))
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 4, 0)
	st, err := r.run(m, 200)
	if st != Failed || err == nil || err.Error() != "no reachable stone within 24 blocks" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.breaks != 0 || r.aborts != 0 {
		t.Errorf("breaks %d aborts %d: nothing was started", r.breaks, r.aborts)
	}
}

func TestMineBlockNeverBreaksTheFloorUnderIt(t *testing.T) {
	w := flatWorld(8)
	w.fill("stone", 0, 0, 0, 7, 0, 7)
	r := withPickaxe(newRig(t, w, feetAt(3, 1, 3)))
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0)
	if st, err := r.run(m, 600); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n, _ := w.Block(protocol.BlockPos{3, 0, 3}); n != "stone" {
		t.Errorf("block under the unit became %q", n)
	}
	if r.Pose().Feet.Y() < 1 {
		t.Errorf("the unit fell to %v", r.Pose().Feet)
	}
}

func TestMineBlockIsNotReadyWithoutAPickaxe(t *testing.T) {
	w := quarry()
	r := newRig(t, w, feetAt(2, 1, 2))
	r.give(1, idCobblestone, 4)
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 4, 0)
	err := m.Ready(r.self())
	if err == nil || err.Error() != "no pickaxe in inventory" {
		t.Fatalf("Ready = %v", err)
	}
}

func TestSkillsRefuseOtherDimensions(t *testing.T) {
	w := quarry()
	w[protocol.BlockPos{5, 1, 5}] = "chest"
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.give(1, idCobblestone, 16)
	r.tracker.Spawn(1, mgl32.Vec3{2.5, 2.62, 2.5}, 0, 0, 1)
	snap := r.self()
	if snap.Dimension != 1 {
		t.Fatal("setup: not in the nether")
	}
	for _, s := range []Skill{
		NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0),
		NewDepositChest(w, r.self, protocol.BlockPos{5, 1, 5}, "cobblestone", 1),
	} {
		if err := s.Ready(snap); err == nil || err.Error() != "only the overworld is supported" {
			t.Errorf("%s: Ready = %v", s.Name(), err)
		}
		if st, err := s.Step(t.Context(), r); st != Failed || err == nil || !strings.Contains(err.Error(), "only the overworld") {
			t.Errorf("%s: Step = %v, %v", s.Name(), st, err)
		}
	}
}

func TestMineBlockStopAbortsALiveBreakOnce(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.stallBreaks = true
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 16, 0)
	_ = m.Ready(r.self())
	for i := 0; i < 400 && r.breaking == nil; i++ {
		if st, _ := m.Step(context.Background(), r); st != Running {
			break
		}
	}
	if r.breaking == nil {
		t.Fatal("no break started")
	}
	m.(Stopper).Stop(r)
	m.(Stopper).Stop(r)
	if r.aborts != 1 || r.breaking != nil {
		t.Errorf("aborts = %d, session = %v", r.aborts, r.breaking)
	}
}

func TestMineBlockIgnoresBlocksOutsideTheArea(t *testing.T) {
	w := quarry()
	w.fill("stone", 4, 1, 2, 4, 1, 2)
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	area := Area{Min: protocol.BlockPos{9, 1, 9}, Max: protocol.BlockPos{11, 2, 11}}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 4, 0, InArea(area))
	if st, err := r.run(m, 800); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n, _ := w.Block(protocol.BlockPos{4, 1, 2}); n != "stone" {
		t.Errorf("the nearer block outside the area became %q", n)
	}

	empty := Area{Min: protocol.BlockPos{0, 5, 0}, Max: protocol.BlockPos{1, 6, 1}}
	r = withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	m = NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0, InArea(empty))
	st, err := r.run(m, 200)
	if st != Failed || err == nil || err.Error() != "no reachable stone in the area" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if strings.ContainsAny(err.Error(), "0123456789") {
		t.Errorf("error carries coordinates: %q", err)
	}
}

// A loaded server finishes a break and offers its drop many ticks late; the
// skill must wait for it, not fail a task that is only slow.
func TestMineBlockToleratesALoadedServer(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.slowBreak, r.slowPickup = 70, 70
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 3, 0)
	if st, err := r.run(m, 3000); st != Done {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// A block broken above a hole drops its item down the hole, two cells under
// the block, where the unit must go to collect it.
func TestMineBlockCollectsDropsThatFallDownAHole(t *testing.T) {
	w := flatWorld(20)
	w.fill("stone", 9, 1, 9, 9, 3, 11)
	w.fill("air", 9, 1, 9, 9, 2, 11)
	r := withPickaxe(newRig(t, w, feetAt(4, 1, 10)))
	area := Area{Min: protocol.BlockPos{9, 3, 9}, Max: protocol.BlockPos{9, 3, 11}}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 3, 0, InArea(area))
	st, err := r.run(m, 1500)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("cobblestone"); got != 3 {
		t.Errorf("cobblestone = %d, want 3", got)
	}
}

// A sapling falls from about one leaf in twenty: the skill must break through
// the empty ones without the pickup wait a rarer drop would cost it.
func TestChancyMineKeepsBreakingPastMissesWithoutLongWaits(t *testing.T) {
	w := flatWorld(20)
	w.fill("oak_leaves", 8, 1, 8, 12, 2, 12)
	r := newRig(t, w, feetAt(2, 1, 2))
	r.leafDropEvery = 10
	// Leaves break in a few ticks by hand.
	r.slowBreak, r.slowOnly = 4, "oak_leaves"
	m := NewMineBlockWith(w, r.self, "oak_leaves", "oak_sapling", "", 2, 0, Chancy(ChancyMisses))
	st, err := r.run(m, 6000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_sapling"); got != 2 {
		t.Errorf("saplings = %d, want 2", got)
	}
	if r.breaks < 20 {
		t.Fatalf("broke %d leaves, want at least 20 for 2 saplings at 1 in 10", r.breaks)
	}
	// The ordinary 40-tick wait would put a leaf at about 48 ticks here.
	if per := r.ticks / r.breaks; per > 40 {
		t.Errorf("%d ticks per leaf: a leaf with no drop is waiting out the full pickup", per)
	}
}

func TestChancyMineGivesUpAtItsOwnLimit(t *testing.T) {
	w := flatWorld(20)
	w.fill("oak_leaves", 9, 1, 9, 11, 2, 11)
	r := newRig(t, w, feetAt(2, 1, 2))
	m := NewMineBlockWith(w, r.self, "oak_leaves", "oak_sapling", "", 1, 0, Chancy(5))
	st, err := r.run(m, 6000)
	if st != Failed || err == nil || err.Error() != "no pickup after 5 breaks" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.breaks != 5 {
		t.Errorf("broke %d leaves, want 5", r.breaks)
	}
}

// lyingDrops reports fixed item entities, one of them only once asked for the
// second time, as a drop the server announces after a break would be.
type lyingDrops struct {
	calls      int
	old, fresh belief.Dropped
}

func (d *lyingDrops) DroppedNear(mgl32.Vec3, float64) []belief.Dropped {
	if d.calls++; d.calls == 1 {
		return []belief.Dropped{d.old}
	}
	return []belief.Dropped{d.old, d.fresh}
}

func TestMineBlockLogsWhatItKnowsOfEachMissedDrop(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.refusePickups = true
	drops := &lyingDrops{
		old:   belief.Dropped{ID: 7, Item: 1, Count: 1, Pos: mgl32.Vec3{1.5, 1, 1.5}},
		fresh: belief.Dropped{ID: 8, Item: 4, Count: 1, Pos: mgl32.Vec3{3.5, 1, 2.5}},
	}
	out := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 16, 0, Reporting(WithLogger(out), WithDrops(drops)))
	if st, _ := r.run(m, 1500); st != Failed {
		t.Fatalf("status %v, want Failed", st)
	}
	var misses []map[string]any
	for _, l := range out.lines {
		if l.event == "pickup_missed" {
			misses = append(misses, l.fields)
		}
	}
	if len(misses) != 3 {
		t.Fatalf("%d pickup_missed lines, want one for each of the 3 breaks", len(misses))
	}
	f := misses[0]
	if f["block"] != "stone" || f["miss"] != 1 {
		t.Errorf("block %v miss %v, want stone 1", f["block"], f["miss"])
	}
	if f["started"] != true || f["free_slots"] != inventorySlots-1 {
		t.Errorf("started %v free_slots %v, want true with only the pickaxe held", f["started"], f["free_slots"])
	}
	for _, key := range []string{"target", "feet", "rest"} {
		if _, ok := f[key]; !ok {
			t.Errorf("no %q in %v", key, f)
		}
	}
	items, _ := f["drops"].([]map[string]any)
	if len(items) != 2 || items[0]["id"] != uint64(7) || items[0]["new"] != false || items[1]["new"] != true {
		t.Errorf("drops = %v, want the one lying before the break and the one that appeared after", f["drops"])
	}
}

func TestMineBlockWithoutADropSourceStillLogsAMiss(t *testing.T) {
	w := quarry()
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	r.refusePickups = true
	out := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 16, 0, Reporting(WithLogger(out)))
	r.run(m, 1500)
	if len(out.lines) != 3 || out.lines[0].fields["drops"] != nil {
		t.Errorf("lines = %v, want 3 misses that say nothing of drops", out.lines)
	}
}

func TestMineBlockDoesNotReuseAnEarlierWatchForABlockItNeverBroke(t *testing.T) {
	w := flatWorld(20)
	w.fill("stone", 10, 1, 2, 10, 1, 2)
	r := withPickaxe(newRig(t, w, feetAt(2, 1, 2)))
	drops := &lyingDrops{old: belief.Dropped{ID: 7, Item: 1, Count: 1, Pos: mgl32.Vec3{10.5, 1, 2.5}}}
	out := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0, Reporting(WithLogger(out), WithDrops(drops))).(*Mine)
	m.watch = dropWatch{before: map[uint64]bool{7: true}, appeared: []belief.Dropped{{ID: 3}}}
	// Another hand takes the block while the unit is still walking to it.
	for range 3 {
		if st, err := m.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v (%v) before the block was taken", st, err)
		}
	}
	w[protocol.BlockPos{10, 1, 2}] = "air"
	r.run(m, 600)
	if len(out.lines) == 0 {
		t.Fatal("no miss logged")
	}
	f := out.lines[0].fields
	if f["started"] != false {
		t.Errorf("started = %v, want false", f["started"])
	}
	items, _ := f["drops"].([]map[string]any)
	for _, it := range items {
		if _, ok := it["new"]; ok || it["id"] == uint64(3) {
			t.Errorf("drops = %v, want nothing carried over from an earlier break", items)
		}
	}
}

func TestMineBlockCollectsADropThatSlidToTheFarSideOfItsCell(t *testing.T) {
	// The stone has a block over it, so its drop is collected from the cell
	// beside it.
	w := flatWorld(20)
	w.fill("stone", 4, 1, 2, 4, 1, 2)
	w.fill("dirt", 4, 2, 2, 4, 2, 2)
	r := withPickaxe(newRig(t, w, feetAt(1, 1, 2)))
	r.slideDrops = true
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0)
	if st, err := r.run(m, 600); st != Done || err != nil {
		t.Fatalf("status %v, err %v, feet %v", st, err, r.Pose().Feet)
	}
}

func TestMineBlockDoesNotStepOverAGapForADrop(t *testing.T) {
	for _, floor := range []string{"air", "lava"} {
		t.Run(floor, func(t *testing.T) {
			w := flatWorld(20)
			w.fill(floor, 3, 0, 0, 3, 0, 19)
			w.fill("stone", 4, 1, 2, 4, 1, 2)
			w.fill("dirt", 4, 2, 2, 4, 2, 2)
			// At the lip, within the distance a step towards the drop is taken.
			r := withPickaxe(newRig(t, w, mgl32.Vec3{2.9, 1, 2.5}))
			r.refusePickups = true
			m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0)
			for range 600 {
				st, _ := m.Step(context.Background(), r)
				if f := r.Pose().Feet; f.Y() < 1 || cellOf(f).X() == 3 {
					t.Fatalf("the unit walked out over the gap: feet %v", f)
				}
				if st != Running {
					return
				}
			}
		})
	}
}

func TestMineBlockLeansOnlyWhereTheWholeWayIsSafe(t *testing.T) {
	// The drop lies at (4,1,2); the unit waits off to one side, so that its
	// step towards the drop runs diagonally past the cell (3,1,2).
	cases := map[string]struct {
		feet  mgl32.Vec3
		world func(simWorld)
		step  float32
	}{
		"open floor": {mgl32.Vec3{3, 1, 1.5}, func(simWorld) {}, 1},
		// Only the unit's side reaches the fire: its middle stays clear.
		"fire beside the step": {mgl32.Vec3{3, 1, 1.4}, func(w simWorld) { w.fill("fire", 3, 1, 2, 3, 1, 2) }, 0},
		// The step ends short of the hole, and only momentum reaches it.
		"a hole just past the step": {mgl32.Vec3{3, 1, 1.52}, func(w simWorld) { w.fill("air", 3, 0, 2, 3, 0, 2) }, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(20)
			c.world(w)
			m := &Mine{world: w, target: protocol.BlockPos{4, 1, 2}}
			if in := m.lean(act.Pose{Feet: c.feet, OnGround: true}); in.Forward != c.step {
				t.Errorf("forward = %v, want %v", in.Forward, c.step)
			}
		})
	}
}

// strayWorld has one stone with dirt over it, so its drop is collected from a
// cell beside it.
func strayWorld() simWorld {
	w := flatWorld(20)
	w.fill("stone", 4, 1, 2, 4, 1, 2)
	w.fill("dirt", 4, 2, 2, 4, 2, 2)
	return w
}

func TestMineBlockCollectsADropThatSlidOutOfItsCell(t *testing.T) {
	w := strayWorld()
	r := withPickaxe(newRig(t, w, feetAt(1, 1, 2)))
	r.slideDrops = true
	r.throwAt = &mgl32.Vec3{4.5, 1.125, 4.4}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0, Reporting(WithDrops(r)))
	if st, err := r.run(m, 600); st != Done || err != nil {
		t.Fatalf("status %v, err %v, feet %v", st, err, r.Pose().Feet)
	}
	if r.breaks != 1 {
		t.Errorf("broke %d blocks, want the one", r.breaks)
	}
}

func TestMineBlockDoesNotCrossAGapForASeenDrop(t *testing.T) {
	for _, floor := range []string{"air", "lava"} {
		t.Run(floor, func(t *testing.T) {
			w := strayWorld()
			w.fill(floor, 0, 0, 3, 19, 0, 3)
			r := withPickaxe(newRig(t, w, feetAt(1, 1, 2)))
			r.slideDrops = true
			r.throwAt = &mgl32.Vec3{4.5, 1.125, 4.4}
			m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0, Reporting(WithDrops(r)))
			for range 600 {
				st, _ := m.Step(context.Background(), r)
				if f := r.Pose().Feet; f.Y() < 1 || f.Z() >= 3 {
					t.Fatalf("the unit walked out over the gap: feet %v", f)
				}
				if st != Running {
					return
				}
			}
		})
	}
}

func TestAHeldMineStaysPutWithADropOutOfReach(t *testing.T) {
	w := strayWorld()
	start := feetAt(3, 1, 2)
	r := withPickaxe(newRig(t, w, start))
	r.slideDrops = true
	r.throwAt = &mgl32.Vec3{4.5, 1.125, 4.4}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 1, 0, Reporting(WithDrops(r))).(*Mine)
	m.hold = true
	r.run(m, 600)
	if r.breaks != 1 || r.Pose().Feet != start {
		t.Errorf("broke %d, feet %v, want 1 with the unit still at %v", r.breaks, r.Pose().Feet, start)
	}
}

// listedDrops reports whatever the test last put in it.
type listedDrops []belief.Dropped

func (d *listedDrops) DroppedNear(mgl32.Vec3, float64) []belief.Dropped { return *d }

func TestMineBlockLeansTowardsOnlyADropItMaySafelyWalkTo(t *testing.T) {
	// The stone was at (4,1,2). The unit is close enough to the middle of that
	// cell to stand still, so any step is towards the drop.
	start := mgl32.Vec3{3.7, 1, 2.5}
	spawn, rest := mgl32.Vec3{4.5, 1.125, 2.6}, mgl32.Vec3{4.5, 1.125, 4.4}
	lying := func(kind int32, pos mgl32.Vec3) belief.Dropped {
		return belief.Dropped{ID: 1, Item: kind, Count: 1, Pos: pos}
	}
	area := func(x0, x1, z1 int32) *Area {
		return &Area{Min: protocol.BlockPos{x0, 1, 0}, Max: protocol.BlockPos{x1, 1, z1}}
	}
	cases := map[string]struct {
		world func(simWorld)
		tool  string
		area  *Area
		// The item is first seen at from and then at rest at at, each the
		// usual spot when left zero.
		from, at mgl32.Vec3
		kind     int32
		old      bool
		gone     bool
		looks    int
		step     float32
	}{
		"slid out of its cell":      {step: 1},
		"past a block on one side":  {world: func(w simWorld) { w.fill("stone", 4, 1, 3, 4, 2, 3) }, step: 1},
		"already in reach":          {at: mgl32.Vec3{4.5, 1.125, 3.6}},
		"too far":                   {at: mgl32.Vec3{4.5, 1.125, 4.6}},
		"beyond a gap":              {world: func(w simWorld) { w.fill("air", 0, 0, 3, 19, 0, 3) }},
		"beyond lava":               {world: func(w simWorld) { w.fill("lava", 0, 0, 3, 19, 0, 3) }},
		"behind a wall":             {world: func(w simWorld) { w.fill("stone", 0, 1, 3, 19, 2, 3) }},
		"down a ledge":              {at: mgl32.Vec3{4.5, 0.125, 4.4}},
		"up on a ledge":             {at: mgl32.Vec3{4.5, 2.125, 4.4}},
		"there before the break":    {old: true},
		"appeared somewhere else":   {from: mgl32.Vec3{2.5, 1.125, 4.4}},
		"another kind":              {kind: idDirt},
		"not yet at rest":           {looks: restLooks},
		"gone again":                {gone: true},
		"felled with an axe":        {tool: "axe"},
		"further out of the area":   {area: area(2, 6, 2)},
		"still inside the area":     {area: area(2, 6, 4), step: 1},
		"already outside, no worse": {area: area(6, 8, 4), step: 1},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(20)
			if c.world != nil {
				c.world(w)
			}
			r := withPickaxe(newRig(t, w, start))
			// Held, so that the wanted kind is known.
			r.give(1, idCobblestone, 1)
			if c.tool == "" {
				c.tool = "pickaxe"
			}
			if c.kind == 0 {
				c.kind = idCobblestone
			}
			if c.from == (mgl32.Vec3{}) {
				c.from = spawn
			}
			if c.at == (mgl32.Vec3{}) {
				c.at = rest
			}
			if c.looks == 0 {
				c.looks = 10
			}
			drops := listedDrops{}
			if c.old {
				drops = listedDrops{lying(c.kind, c.from)}
			}
			m := &Mine{world: w, self: r.self, item: "cobblestone", tool: c.tool, area: c.area,
				target: protocol.BlockPos{4, 1, 2}, drops: &drops}
			m.startWatch()
			drops = listedDrops{lying(c.kind, c.from)}
			m.watchDrops()
			drops = listedDrops{lying(c.kind, c.at)}
			for range c.looks - 1 {
				m.watchDrops()
			}
			if c.gone {
				drops = nil
				m.watchDrops()
			}
			in := m.lean(act.Pose{Feet: start, OnGround: true})
			if in.Forward != c.step {
				t.Fatalf("forward = %v, want %v", in.Forward, c.step)
			}
			// Due south: the unit is already in reach from west to east.
			if c.step != 0 && math.Abs(float64(in.Yaw)) > 1 {
				t.Errorf("yaw = %v, want 0", in.Yaw)
			}
			if in := m.lean(act.Pose{Feet: start}); in.Forward != 0 {
				t.Error("stepped while off the ground")
			}
		})
	}
}

func TestMineBlockDoesNotFollowADropForABlockItNeverBroke(t *testing.T) {
	w := flatWorld(20)
	drops := listedDrops{{ID: 1, Count: 1, Pos: mgl32.Vec3{4.5, 1.125, 4.4}}}
	r := withPickaxe(newRig(t, w, feetAt(3, 1, 2)))
	m := &Mine{world: w, self: r.self, item: "cobblestone", tool: "pickaxe", target: protocol.BlockPos{4, 1, 2}, drops: &drops}
	for range 10 {
		m.watchDrops()
	}
	if in := m.lean(act.Pose{Feet: mgl32.Vec3{3.7, 1, 2.5}, OnGround: true}); in.Forward != 0 {
		t.Error("with nothing noted before a break, no item can be called new")
	}
}
