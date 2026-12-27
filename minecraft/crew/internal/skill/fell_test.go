package skill

import (
	"fmt"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	idAxe = 313
	// The tree stands at (8, *, 8) on a floor at y=0, so its logs run from
	// y=1 up.
	treeX, treeZ = 8, 8
)

// oak is a trunk of n logs with a two-layer canopy of radius two around the
// top, as the oak feature grows.
func oak(n int) simWorld {
	w := flatWorld(18)
	w.fill("air", 0, 7, 0, 17, 16, 17)
	w.fill("oak_log", treeX, 1, treeZ, treeX, int32(n), treeZ)
	for y := int32(n - 1); y <= int32(n); y++ {
		for dx := int32(-2); dx <= 2; dx++ {
			for dz := int32(-2); dz <= 2; dz++ {
				if c := (protocol.BlockPos{treeX + dx, y, treeZ + dz}); w[c] == "air" && (dx != 0 || dz != 0) {
					w[c] = "oak_leaves"
				}
			}
		}
	}
	w.fill("oak_leaves", treeX-1, int32(n)+1, treeZ-1, treeX+1, int32(n)+2, treeZ+1)
	w[protocol.BlockPos{treeX, int32(n) + 1, treeZ}] = "oak_leaves"
	return w
}

func logsLeft(w simWorld) int { return w.count("oak_log") }

func fellRig(t *testing.T, w simWorld, dirt int) *rig {
	t.Helper()
	r := newRig(t, w, feetAt(3, 1, 3))
	r.give(0, idAxe, 1)
	if dirt > 0 {
		r.give(1, idDirt, dirt)
	}
	return r
}

func newFell(w simWorld, r *rig, qty int, opts ...MineOption) Skill {
	return NewFell(w, r.self, "oak_log", "oak_log", "axe", qty, 0, opts)
}

func onGround(t *testing.T, r *rig) {
	t.Helper()
	if p := r.Pose(); math.Abs(float64(p.Feet.Y())-1) > 0.01 || !p.OnGround {
		t.Errorf("unit ended at height %.2f, on ground %v; want standing on the ground", p.Feet.Y(), p.OnGround)
	}
}

func TestFellTakesAFullTreeIncludingLogsAboveReach(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 3)
	f := newFell(w, r, 7)
	if err := f.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
	if r.placed == 0 {
		t.Error("no pillar was built, yet the top log is above ground reach")
	}
	if got := w.count("dirt"); got != 18*18 {
		t.Errorf("dirt blocks = %d, want only the floor: the pillar must be taken down", got)
	}
	if got := r.have("dirt"); got != 3 {
		t.Errorf("dirt held = %d, want the pillar's blocks back", got)
	}
	if r.maxRise > 1.3 {
		t.Errorf("placed from %.2f above the target: not a jump", r.maxRise)
	}
	onGround(t, r)
}

func TestFellPlacesEveryPillarBlockOnItsFirstJump(t *testing.T) {
	t.Parallel()
	w := oak(8)
	r := fellRig(t, w, 3)
	f := newFell(w, r, 8).(*Fell)
	wasted := 0
	r.onTick = func() { wasted = max(wasted, f.tries) }
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placed < 2 {
		t.Fatalf("placed %d blocks; want a pillar with more than one", r.placed)
	}
	if wasted > 0 {
		t.Errorf("%d placement tries failed: a jump asked for on the landing tick is dropped", wasted)
	}
}

func TestFellPlacesTheSecondPillarBlockFromTheStackAsItIsNow(t *testing.T) {
	t.Parallel()
	w := oak(8)
	r := fellRig(t, w, 2)
	s := newFell(w, r, 8)
	if st, err := r.run(s, 6000); st != Done || err != nil {
		t.Fatalf("got %v, %v with %d logs left; want done", st, err, logsLeft(w))
	}
	if r.placeClicks != r.placed {
		t.Errorf("%d placement clicks for %d blocks placed; want none refused", r.placeClicks, r.placed)
	}
}

func TestFellUsesOneBlockForAOneBlockPillar(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 1)
	if st, err := r.run(newFell(w, r, 7), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
	if r.placed != 1 || r.have("dirt") != 1 {
		t.Errorf("placed %d blocks and held %d dirt; want one pillar block returned", r.placed, r.have("dirt"))
	}
}

func TestFellTakesOnlyWhatItNeeds(t *testing.T) {
	w := oak(5)
	r := fellRig(t, w, 3)
	if st, err := r.run(newFell(w, r, 2), 2000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placed != 0 {
		t.Errorf("built %d pillar blocks for logs within reach", r.placed)
	}
	if got := r.have("oak_log"); got != 2 {
		t.Errorf("oak_log = %d, want 2", got)
	}
}

func TestFellClearsLeavesInTheWayOfThePillarOnly(t *testing.T) {
	t.Parallel()
	w := oak(7)
	// Leaves hang over every column beside the trunk, where the unit's
	// head and jump need room.
	w.fill("oak_leaves", treeX-1, 3, treeZ-1, treeX+1, 3, treeZ+1)
	w[protocol.BlockPos{treeX, 3, treeZ}] = "oak_log"
	before := w.count("oak_leaves")
	r := fellRig(t, w, 3)
	if st, err := r.run(newFell(w, r, 7), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	cleared := before - w.count("oak_leaves")
	if cleared < 1 || cleared > 3 {
		t.Errorf("cleared %d leaves, want the few in one column and not the canopy", cleared)
	}
	onGround(t, r)
}

func TestFellSkipsLeafThatDisappearsAfterPlanning(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("oak_leaves", treeX-1, 3, treeZ-1, treeX+1, 3, treeZ+1)
	w[protocol.BlockPos{treeX, 3, treeZ}] = "oak_log"
	r := fellRig(t, w, 3)
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 7, 0, nil).(*Fell)
	for i := 0; i < 1000 && (f.phase != fWalk || len(f.leaves) == 0); i++ {
		if st, err := f.Step(t.Context(), r); st == Failed || err != nil {
			t.Fatalf("planning stopped with status %v, err %v", st, err)
		}
	}
	if f.phase != fWalk || len(f.leaves) == 0 || f.brk.name != "" {
		t.Fatal("fell skill did not stop after planning leaves and before clearing")
	}
	w[f.leaves[0]] = "air"
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v after planned leaf disappeared", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
}

func TestFellWithNothingToBuildWithTakesWhatItReaches(t *testing.T) {
	t.Parallel()
	w := oak(8)
	r := fellRig(t, w, 0)
	st, err := r.run(newFell(w, r, 8), 3000)
	if st != Failed || err == nil || err.Error() != "no reachable oak_log within 24 blocks" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placed != 0 {
		t.Error("placed a block it did not hold")
	}
	if got := r.have("oak_log"); got < 6 {
		t.Errorf("oak_log = %d, want every log in ground reach", got)
	}
	onGround(t, r)
}

func TestFellLeavesLogsBeyondAPillarAndStaysSafe(t *testing.T) {
	t.Parallel()
	w := oak(10)
	r := fellRig(t, w, 4)
	st, err := r.run(newFell(w, r, 10), 5000)
	if st != Failed || err == nil {
		t.Fatalf("status %v, err %v; the top log is out of reach even from a pillar", st, err)
	}
	if got := r.have("oak_log"); got != 8 {
		t.Errorf("oak_log = %d, want 8", got)
	}
	if r.maxRise > 1.3 {
		t.Errorf("rise %.2f", r.maxRise)
	}
	if got := w.count("dirt"); got != 18*18 {
		t.Errorf("dirt blocks = %d: pillar left behind", got)
	}
	onGround(t, r)
}

func TestFellStaysInsideTheArea(t *testing.T) {
	t.Parallel()
	w := oak(7)
	// A second tree outside the area, nearer the unit.
	w.fill("oak_log", 4, 1, 4, 4, 5, 4)
	r := fellRig(t, w, 3)
	area := Area{Min: protocol.BlockPos{6, 1, 6}, Max: protocol.BlockPos{10, 12, 10}}
	if st, err := r.run(newFell(w, r, 7, InArea(area)), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := w.count("oak_log"); n != 5 {
		t.Errorf("logs left = %d, want the 5 of the tree outside the area", n)
	}
}

func TestFellResumesAfterAFightAtAnyPoint(t *testing.T) {
	t.Parallel()
	for n := 1; n < 700; n += 11 {
		w := oak(7)
		r := fellRig(t, w, 3)
		f := newFell(w, r, 7)
		if interrupt(t, r, f, n) {
			continue
		}
		st, err := r.run(f, 5000)
		if st != Done || err != nil {
			t.Fatalf("interrupted at %d: status %v, err %v", n, st, err)
		}
		if got := r.have("oak_log"); got != 7 {
			t.Errorf("interrupted at %d: oak_log = %d, want 7", n, got)
		}
		onGround(t, r)
		if got := w.count("dirt"); got != 18*18 {
			t.Errorf("interrupted at %d: %d dirt blocks, pillar left behind", n, got-18*18)
		}
	}
}

func TestFellStopAbortsOnceAndSendsOneInput(t *testing.T) {
	w := oak(7)
	r := fellRig(t, w, 3)
	f := newFell(w, r, 7)
	r.stallBreaks = true
	for i := 0; i < 400 && r.breaking == nil; i++ {
		f.Step(t.Context(), r)
	}
	if r.breaking == nil {
		t.Fatal("no break started")
	}
	before := r.ticks
	f.(Stopper).Stop(r)
	f.(Stopper).Stop(r)
	if r.aborts != 1 || r.ticks-before != 1 {
		t.Errorf("aborts %d, inputs %d", r.aborts, r.ticks-before)
	}
}

func TestFellRefusesTheNetherAndNeedsAnAxe(t *testing.T) {
	w := oak(5)
	r := newRig(t, w, feetAt(3, 1, 3))
	if err := newFell(w, r, 1).Ready(r.self()); err == nil || err.Error() != "no axe in inventory" {
		t.Errorf("Ready = %v", err)
	}
	r.give(0, idAxe, 1)
	r.tracker.Spawn(1, mgl32.Vec3{3.5, 2.62, 3.5}, 0, 0, 1)
	if st, err := newFell(w, r, 1).Step(t.Context(), r); st != Failed || err == nil {
		t.Errorf("Step = %v, %v", st, err)
	}
}

func TestFellBuildsWithCobblestoneWhenItHasAPickaxe(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := newRig(t, w, feetAt(3, 1, 3))
	r.give(0, idAxe, 1)
	r.give(1, idWoodenPick, 1)
	r.give(2, idCobblestone, 3)
	if st, err := r.run(newFell(w, r, 7), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placed == 0 || w.count("cobblestone") != 0 || r.have("cobblestone") != 3 {
		t.Errorf("placed %d, cobblestone in world %d, held %d: the pillar must go back", r.placed, w.count("cobblestone"), r.have("cobblestone"))
	}
	onGround(t, r)
}

func TestFellDoesNotBuildWithCobblestoneItCannotBreak(t *testing.T) {
	w := oak(7)
	r := newRig(t, w, feetAt(3, 1, 3))
	r.give(0, idAxe, 1)
	r.give(2, idCobblestone, 3)
	if st, _ := r.run(newFell(w, r, 7), 3000); st != Failed || r.placed != 0 {
		t.Errorf("status %v, placed %d", st, r.placed)
	}
}

func TestFellWalksOntoAPillarSpotFromInsideTheBrakeDistance(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 3)
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 7, 0, nil).(*Fell)
	for i := 0; i < 2000 && f.phase != fWalk; i++ {
		if st, err := f.Step(t.Context(), r); st != Running || err != nil {
			t.Fatalf("planning stopped with status %v, err %v", st, err)
		}
	}
	if f.phase != fWalk {
		t.Fatal("fell skill never planned a pillar")
	}
	// The navigator stops pushing within brakeDistance (0.4) of its goal, so a
	// unit left 0.32 from the ground cell's centre, as seen live, gets no
	// nearer. Offset away from the trunk to stay clear of it.
	g := f.ground
	away := mgl32.Vec2{float32(g.X() - treeX), float32(g.Z() - treeZ)}.Normalize().Mul(0.32)
	feet := mgl32.Vec3{float32(g.X()) + 0.5 + away.X(), float32(g.Y()), float32(g.Z()) + 0.5 + away.Y()}
	r.send(&packet.CorrectPlayerMovePrediction{Position: feet.Add(mgl32.Vec3{0, 1.62, 0}), OnGround: true})
	if err := r.Tick(actIdle(r)); err != nil {
		t.Fatal(err)
	}
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
}

// stepUntil steps the fell skill until cond holds, failing if it stops first.
func stepUntil(t *testing.T, r *rig, f *Fell, cond func() bool) {
	t.Helper()
	for i := 0; i < 3000 && !cond(); i++ {
		if st, err := f.Step(t.Context(), r); st != Running || err != nil {
			t.Fatalf("stopped early with status %v, err %v", st, err)
		}
	}
	if !cond() {
		t.Fatal("condition never reached")
	}
}

func TestFellCollectsALogWhoseGroundDropArrivedAfterPlanning(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 3)
	f := newFell(w, r, 7).(*Fell)
	// The last log mined from the ground is picked up only once the unit is
	// walking to its pillar, as a drop that bounced away is live.
	stepUntil(t, r, f, func() bool { return r.breaks == 6 })
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return f.phase == fWalk })
	if got := r.have("oak_log"); got != 5 {
		t.Fatalf("oak_log at planning = %d, want 5 with one drop still on the ground", got)
	}
	r.refusePickups = false
	stepUntil(t, r, f, func() bool { return f.phase == fCut })
	// The top log's drop is not picked up from the pillar, so the unit must
	// still collect it from the ground.
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return f.phase == fCollect })
	r.refusePickups = false
	// It bounced past the pillar's foot, as drops do live, so only a visit to
	// the trunk's column collects it.
	for i := range r.drops {
		if r.drops[i].item == idOakLog {
			r.drops[i].at[0] += 1.2
		}
	}
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
}

func TestFellResumesAfterAFightThatTookTheUnitOffItsPillar(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 3)
	f := newFell(w, r, 7).(*Fell)
	stepUntil(t, r, f, func() bool { return f.phase == fCut })
	f.Stop(r)
	// The defence chased a mob away from the tree, out of reach of the pillar.
	r.send(&packet.CorrectPlayerMovePrediction{Position: feetAt(2, 1, 2).Add(mgl32.Vec3{0, 1.62, 0}), OnGround: true})
	for i := 0; i < 3; i++ {
		if err := r.Tick(actIdle(r)); err != nil {
			t.Fatal(err)
		}
	}
	f.Resume()
	if st, err := r.run(f, 5000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
	if got := w.count("dirt"); got != 18*18 {
		t.Errorf("%d dirt blocks left in the world, want the pillar taken down", got-18*18)
	}
	if got := r.have("dirt"); got != 3 {
		t.Errorf("dirt held = %d, want all 3 back", got)
	}
	onGround(t, r)
}

// On a loaded server a tree whose logs are all above ground reach is cut only
// from the pillar, and the drops must still be waited for once on the ground.
func TestFellCollectsPillarCutLogsOnALoadedServer(t *testing.T) {
	w := oak(7)
	w.fill("air", treeX, 1, treeZ, treeX, 6, treeZ)
	r := fellRig(t, w, 3)
	r.slowBreak, r.slowPickup, r.slowOnly = 150, 200, "oak_log"
	if st, err := r.run(newFell(w, r, 1), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 1 {
		t.Errorf("oak_log = %d, want 1", got)
	}
	if r.placed == 0 {
		t.Error("no pillar was built, yet the only log is above ground reach")
	}
	onGround(t, r)
}

// rigDrops reports the drops lying in the rig as item entities.
type rigDrops struct{ r *rig }

func (s rigDrops) DroppedNear(pos mgl32.Vec3, radius float64) []belief.Dropped {
	var out []belief.Dropped
	for i, d := range s.r.drops {
		if math.Hypot(float64(d.at.X()-pos.X()), float64(d.at.Z()-pos.Z())) <= radius {
			out = append(out, belief.Dropped{ID: uint64(i), Item: d.item, Count: 1, Pos: d.at})
		}
	}
	return out
}

// aside runs a chopper after one log too high to reach from the ground until it
// is down from the pillar, then lays that log's drop at each place given.
// prepare shapes the ground before the unit starts.
func aside(t *testing.T, prepare func(simWorld), at ...mgl32.Vec3) (*rig, *Fell, *capture) {
	t.Helper()
	w := oak(7)
	w.fill("air", treeX, 1, treeZ, treeX, 6, treeZ)
	// Ground thick enough to dig holes in.
	w.fill("stone", 0, -4, 0, 17, -1, 17)
	if prepare != nil {
		prepare(w)
	}
	r := fellRig(t, w, 3)
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))}, WithDrops(rigDrops{r}), WithLogger(out)).(*Fell)
	stepUntil(t, r, f, func() bool { return f.phase == fCut })
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return f.phase == fCollect })
	var rest []drop
	var log drop
	for _, d := range r.drops {
		if d.item == idOakLog {
			log = d
		} else {
			rest = append(rest, d)
		}
	}
	if log.item != idOakLog {
		t.Fatal("no log lying after the cut")
	}
	for _, p := range at {
		log.at = p
		rest = append(rest, log)
	}
	r.drops = rest
	r.refusePickups = false
	return r, f, out
}

func strayVisits(c *capture) (n int) {
	for _, l := range c.lines {
		if l.event == "fell_stray" {
			n++
		}
	}
	return n
}

// lying is where an item rests on the floor of the cell at (x, y, z).
func lying(x, y, z int) mgl32.Vec3 {
	return mgl32.Vec3{float32(x) + 0.5, float32(y) + 0.125, float32(z) + 0.5}
}

// A log cut high up can land clear of both the trunk's column and the
// pillar's foot, and with no tree left nothing else makes up the count.
func TestFellGoesAfterALogThatLandedAside(t *testing.T) {
	t.Parallel()
	hole := func(depth int32) func(simWorld) {
		return func(w simWorld) { w.fill("air", treeX, 1-depth, treeZ-3, treeX, 0, treeZ-3) }
	}
	for _, tt := range []struct {
		name    string
		prepare func(simWorld)
		at      mgl32.Vec3
		fetched bool
	}{
		{"on the ground", nil, lying(treeX, 1, treeZ-3), true},
		{"in a hole one deep", hole(1), lying(treeX, 0, treeZ-3), true},
		{"in a hole two deep", hole(2), lying(treeX, -1, treeZ-3), false},
		{"in a hole three deep", hole(3), lying(treeX, -2, treeZ-3), false},
		{"far below", func(w simWorld) { w.fill("air", treeX, -3, treeZ-3, treeX, -2, treeZ-3) }, lying(treeX, -3, treeZ-3), false},
		{"beyond the radius", nil, lying(treeX, 1, treeZ-8), false},
		{"where the unit cannot stand", func(w simWorld) { w[protocol.BlockPos{treeX, 2, treeZ - 3}] = "stone" }, lying(treeX, 1, treeZ-3), true},
		{"two steps down", func(w simWorld) {
			w.fill("air", treeX, 0, treeZ+3, treeX, 0, treeZ+4)
			w[protocol.BlockPos{treeX, -1, treeZ + 4}] = "air"
		}, lying(treeX, -1, treeZ+4), false},
		{"two steps up", func(w simWorld) {
			w[protocol.BlockPos{treeX, 1, treeZ + 3}] = "stone"
			w.fill("stone", treeX, 1, treeZ+4, treeX, 2, treeZ+4)
		}, lying(treeX, 3, treeZ+4), false},
		{"past a drop of two on the way", func(w simWorld) {
			w.fill("air", 0, -1, treeZ+3, 17, 0, treeZ+4)
			w.fill("air", 0, 0, treeZ+5, 17, 0, treeZ+5)
		}, lying(treeX, 1, treeZ+6), false},
		{"two up, over a cell that is level enough", func(w simWorld) {
			w[protocol.BlockPos{treeX, 1, treeZ + 3}] = "stone"
			w.fill("stone", treeX, 1, treeZ+4, treeX, 2, treeZ+4)
			w[protocol.BlockPos{treeX, 4, treeZ + 4}] = "stone"
		}, lying(treeX, 3, treeZ+4), false},
		{"level, beside only a cell two down", func(w simWorld) {
			w.fill("air", 0, 0, treeZ+3, 17, 0, treeZ+5)
			w.fill("air", 0, -1, treeZ+4, 17, -1, treeZ+4)
			w.fill("stone", 0, 1, treeZ+5, 17, 1, treeZ+5)
		}, lying(treeX, 0, treeZ+5), false},
		{"past a trench it would leap", func(w simWorld) { w.fill("air", 0, -4, treeZ+3, 17, 0, treeZ+3) }, lying(treeX, 1, treeZ+4), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, f, _ := aside(t, tt.prepare, tt.at)
			st, err := r.run(f, 4000)
			if tt.fetched && (st != Done || r.have("oak_log") != 1) {
				t.Errorf("status %v, err %v, oak_log %d; want the log collected", st, err, r.have("oak_log"))
			}
			if !tt.fetched && (st != Failed || r.have("oak_log") != 0) {
				t.Errorf("status %v, err %v, oak_log %d; want it left", st, err, r.have("oak_log"))
			}
			onGround(t, r)
		})
	}
}

func wantLeftBehind(t *testing.T, st Status, err error, out *capture, left int) {
	t.Helper()
	want := fmt.Sprintf("no pickup for %d cut oak_log, left behind", left)
	if st != Failed || err == nil || err.Error() != want {
		t.Errorf("status %v, err %v; want %q", st, err, want)
	}
	var lines []map[string]any
	for _, l := range out.lines {
		if l.event == "mine_no_source" {
			lines = append(lines, l.fields)
		}
	}
	if len(lines) != 1 || lines[0]["why"] != "drop_lost" || lines[0]["left"] != left {
		t.Errorf("mine_no_source = %v, want one with why drop_lost and left %d", lines, left)
	}
}

// With the only tree cut and its drop in a hole the unit cannot get back out
// of, saying no log could be reached would hide what happened.
func TestFellSaysADropCutFromAPillarWasLeftBehind(t *testing.T) {
	t.Parallel()
	hole := func(w simWorld) { w.fill("air", treeX, -1, treeZ-3, treeX, 0, treeZ-3) }
	r, f, out := aside(t, hole, lying(treeX, -1, treeZ-3))
	st, err := r.run(f, 4000)
	wantLeftBehind(t, st, err, out, 1)
	onGround(t, r)
}

func TestFellSaysADropCutFromTheGroundWasLeftBehind(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 2, treeZ, treeX, 7, treeZ)
	r := fellRig(t, w, 3)
	r.refusePickups = true
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))})
	st, err := r.run(f, 4000)
	wantLeftBehind(t, st, err, out, 1)
}

// The block can go before the skill sees it go, with a fight in between.
func TestFellCountsALogThatFellAsAFightBegan(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 1, treeZ, treeX, 6, treeZ)
	r := fellRig(t, w, 3)
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))}).(*Fell)
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return r.breaks == 1 })
	f.Stop(r)
	f.Resume()
	st, err := r.run(f, 4000)
	wantLeftBehind(t, st, err, out, 1)
}

func TestFellWithEveryDropCollectedSaysNoLogIsLeft(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		late bool
	}{
		{"collected at once", false},
		{"one collected after the unit gave up waiting for it", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := oak(7)
			r := fellRig(t, w, 3)
			out := &capture{}
			f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 8, 0, []MineOption{Reporting(WithLogger(out))}).(*Fell)
			if tt.late {
				r.refusePickups = true
				stepUntil(t, r, f, func() bool { return f.mine.misses == 1 })
				r.refusePickups = false
			}
			st, err := r.run(f, 4000)
			if st != Failed || err == nil || err.Error() != "no reachable oak_log within 24 blocks" {
				t.Errorf("status %v, err %v", st, err)
			}
			if got := r.have("oak_log"); got != 7 {
				t.Errorf("oak_log = %d, want all 7", got)
			}
			wantSourceLog(t, out, whyNoneLeft, "mine_no_source")
		})
	}
}

// axeless is a chopper that upkeep will craft an axe for out of the logs it
// fells, asked for more logs than the 18 standing.
func axeless(t *testing.T) (*shop, *ToolUpkeep, *Fell) {
	t.Helper()
	w := flatWorld(20)
	w.fill("oak_log", 9, 1, 9, 11, 2, 11)
	w.fill("chest", 8, 1, 5, 8, 1, 5)
	s := newShop(newRig(t, w, feetAt(2, 1, 2)))
	f := NewFell(w, s.self, "oak_log", "oak_log", "axe", 100, 0, []MineOption{Reporting(WithLogger(&s.log))}).(*Fell)
	return s, NewToolUpkeep(w, s.self, chestPos, "axe", f, WithLogger(&s.log)).(*ToolUpkeep), f
}

// loseLog removes the drop of the log just cut.
func loseLog(t *testing.T, r *rig) {
	t.Helper()
	if n := len(r.drops); n == 0 || r.drops[n-1].item != idOakLog {
		t.Fatalf("no log just dropped: %v", r.drops)
	}
	r.drops = r.drops[:len(r.drops)-1]
}

func TestFellDoesNotCallSpentLogsLeftBehind(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		lost bool
		// late holds one drop back until upkeep is at work, where only the
		// spending and the arrival together would show.
		late bool
	}{
		{name: "every drop collected"},
		{name: "one drop lost", lost: true},
		{name: "one collected while the axe is made", late: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, up, _ := axeless(t)
			held := false
			st, err := s.run(t, up, 8000, func() bool {
				if (tt.lost || tt.late) && !held && s.breaks == 2 {
					held = true
					loseLog(t, s.rig)
				}
				if tt.late && held && len(s.crafted) == 0 && up.chain != nil && s.have("oak_log") >= 3 {
					tt.late = false
					s.pickUp(idOakLog)
				}
				return false
			})
			if len(s.crafted) == 0 || s.have("wooden_axe") != 1 {
				t.Fatalf("no axe was made from the logs; crafted %v", s.crafted)
			}
			want := "no reachable oak_log within 24 blocks"
			if tt.lost {
				want = "no pickup for 1 cut oak_log, left behind"
			}
			if st != Failed || err == nil || err.Error() != want {
				t.Errorf("status %v, err %v; want %q", st, err, want)
			}
		})
	}
}

func TestFellDoesNotCallLogsTakenFromItLeftBehind(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := fellRig(t, w, 3)
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 8, 0, nil).(*Fell)
	stepUntil(t, r, f, func() bool { return r.have("oak_log") == 3 })
	// Seen by the skill before one is taken, as a later tick would have it.
	stepUntil(t, r, f, func() bool { return f.held == 3 })
	// One, as more than two gone at once reads to the mine skill as misses.
	for i, st := range r.inv {
		if st.item == idOakLog {
			r.inv[i].count--
			r.send(&packet.InventorySlot{Slot: uint32(i), NewItem: instance(r.inv[i])})
			break
		}
	}
	st, err := r.run(f, 4000)
	if st != Failed || err == nil || err.Error() != "no reachable oak_log within 24 blocks" {
		t.Errorf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 6 {
		t.Errorf("oak_log = %d, want every log but the one taken", got)
	}
}

func TestFellCountsALogCutFromTheGroundAsAFightBegan(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 2, treeZ, treeX, 7, treeZ)
	r := fellRig(t, w, 3)
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))}).(*Fell)
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return r.breaks == 1 })
	f.Stop(r)
	f.Resume()
	st, err := r.run(f, 4000)
	wantLeftBehind(t, st, err, out, 1)
}

// The break lands with the fight already on, after the skill was stopped.
func TestFellCountsALogSeenGoneOnlyDuringAFight(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		after string
		left  int
	}{
		{"gone", "air", 1},
		{"out of sight", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := oak(7)
			w.fill("air", treeX, 2, treeZ, treeX, 7, treeZ)
			r := fellRig(t, w, 3)
			out := &capture{}
			// The logger comes with the skill's own options only.
			f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, nil, WithLogger(out)).(*Fell)
			stepUntil(t, r, f, func() bool { return f.mine.sessionOpen })
			log := f.mine.target
			f.Stop(r)
			if tt.after == "" {
				delete(w, log)
			} else {
				w[log] = tt.after
			}
			f.Resume()
			if got := f.leftBehind(); got != tt.left {
				t.Fatalf("left behind = %d, want %d", got, tt.left)
			}
			if tt.left == 0 {
				return
			}
			st, err := r.run(f, 4000)
			wantLeftBehind(t, st, err, out, tt.left)
		})
	}
}

// Logs the unit set out with are not the drops of what it went on to cut.
func TestFellSaysADropWasLeftBehindThoughItAlreadyHeldLogs(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 2, treeZ, treeX, 7, treeZ)
	r := fellRig(t, w, 3)
	r.give(2, idOakLog, 4)
	r.refusePickups = true
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))})
	st, err := r.run(f, 4000)
	wantLeftBehind(t, st, err, out, 1)
}

// A server may refuse a break after showing it, and then nothing was dropped.
func TestFellDoesNotCountALogThatWasPutBack(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 1, treeZ, treeX, 6, treeZ)
	r := fellRig(t, w, 3)
	out := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 1, 0, []MineOption{Reporting(WithLogger(out))}).(*Fell)
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return len(f.mine.cut) == 1 })
	w[f.mine.cut[0]] = "oak_log"
	loseLog(t, r)
	st, err := r.run(f, 4000)
	if st != Failed || err == nil || err.Error() != "no reachable oak_log within 24 blocks" {
		t.Errorf("status %v, err %v", st, err)
	}
}

// Drops a full pack refuses are gone to once a cell, however many lie there.
func TestFellTriesEachStrayCellOnce(t *testing.T) {
	t.Parallel()
	one, two := lying(treeX, 1, treeZ-3), lying(treeX, 1, treeZ+3)
	r, f, out := aside(t, nil, one, one, one, two)
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return f.phase != fCollect })
	if got := strayVisits(out); got != 2 {
		t.Errorf("%d walks to strays, want one to each of 2 cells", got)
	}
}

func TestFellDoesNotSetOffForAStrayThatHasGone(t *testing.T) {
	t.Parallel()
	r, f, out := aside(t, nil, lying(treeX, 1, treeZ-3), lying(treeX, 1, treeZ+3))
	r.refusePickups = true
	stepUntil(t, r, f, func() bool { return strayVisits(out) == 1 })
	r.drops = nil
	stepUntil(t, r, f, func() bool { return f.phase != fCollect })
	if got := strayVisits(out); got != 1 {
		t.Errorf("%d walks to strays, want none after the other had gone", got)
	}
}

func TestFellWithItsLogsDoesNotLookForMoreOverShortDirt(t *testing.T) {
	t.Parallel()
	r, f, out := aside(t, nil, lying(treeX, 1, treeZ), lying(treeX, 1, treeZ-5))
	// The pillar's block is lost, so the pickups never all come back.
	var kept []drop
	for _, d := range r.drops {
		if d.item == idOakLog {
			kept = append(kept, d)
		}
	}
	r.drops = kept
	f.matBase = 4
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := strayVisits(out); got != 0 {
		t.Errorf("%d walks to strays, want none with the logs complete", got)
	}
}

// What was visited belongs to one pillar: a drop from the next may land where
// an earlier one did.
func TestFellForgetsVisitedStrayCellsBetweenPillars(t *testing.T) {
	t.Parallel()
	_, f, _ := aside(t, nil)
	f.visited = map[protocol.BlockPos]bool{{1, 1, 1}: true}
	f.back(nil)
	if f.visited != nil {
		t.Errorf("visited = %v after collecting, want it cleared", f.visited)
	}
}

// The column under a cut log is walked to however deep it lies: only a drop
// seen lying somewhere else is held to a way the unit can walk back.
func TestFellStillDropsIntoTheColumnUnderALog(t *testing.T) {
	t.Parallel()
	w := oak(7)
	w.fill("air", treeX, 1, treeZ, treeX, 6, treeZ)
	w.fill("stone", 0, -4, 0, 17, -1, 17)
	// Two deep under the log, with a step out on the far side.
	w.fill("air", treeX, -1, treeZ, treeX, 0, treeZ)
	w[protocol.BlockPos{treeX, 0, treeZ + 1}] = "air"
	r := fellRig(t, w, 3)
	if st, err := r.run(newFell(w, r, 1), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 1 {
		t.Errorf("oak_log = %d, want 1", got)
	}
}

// Logs are gone after only around the pillar that cut them.
func TestFellKeepsOnlyTheLatestPillarsLogs(t *testing.T) {
	t.Parallel()
	_, f, _ := aside(t, nil)
	first, second := protocol.BlockPos{1, 7, 1}, protocol.BlockPos{12, 7, 12}
	for _, log := range []protocol.BlockPos{first, second} {
		f.mine.felled = []protocol.BlockPos{log}
		f.initCollect()
	}
	if len(f.fallen) != 1 || f.fallen[0] != second {
		t.Errorf("fallen = %v, want only %v", f.fallen, second)
	}
}

func TestRiskyRefusesLeapsAndDeepDrops(t *testing.T) {
	from := protocol.BlockPos{0, 5, 0}
	for _, tt := range []struct {
		name string
		plan []protocol.BlockPos
		want bool
	}{
		{"level and one down", []protocol.BlockPos{{1, 5, 0}, {2, 4, 0}, {3, 5, 0}}, false},
		{"two down", []protocol.BlockPos{{1, 3, 0}}, true},
		{"two down later", []protocol.BlockPos{{1, 5, 0}, {2, 3, 0}}, true},
		{"a leap", []protocol.BlockPos{{2, 5, 0}}, true},
	} {
		if got := risky(simWorld{}, from, 5, tt.plan); got != tt.want {
			t.Errorf("%s: risky = %v, want %v", tt.name, got, tt.want)
		}
	}
}
