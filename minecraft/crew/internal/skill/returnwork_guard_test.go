package skill

import (
	"context"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// buried lays stone too deep under the whole field for any cell to reach.
func buried(w simWorld) {
	w.fill("dirt", 0, -7, 0, 63, -1, 63)
	w.fill("stone", 0, -12, 0, 63, -8, 63)
}

func TestMineWalksBackPastBuriedStone(t *testing.T) {
	t.Parallel()
	w, area := yard()
	deep := Area{Min: protocol.BlockPos{8, -12, 8}, Max: protocol.BlockPos{50, 3, 12}}
	buried(w)
	for name, c := range map[string]struct {
		feet float32
		opts []MineOption
	}{
		"area":             {50, []MineOption{InArea(area)}},
		"area underground": {50, []MineOption{InArea(deep)}},
		"no area":          {5, nil},
	} {
		world := simWorld{}
		for k, v := range w {
			world[k] = v
		}
		r := withPickaxe(newRig(t, world, feetAt(c.feet, 1, 10)))
		m := NewMineBlockWith(world, r.self, "stone", "cobblestone", "pickaxe", 8, 0, c.opts...)
		if c.opts == nil {
			stepN(t, r, m, 80)
			carry(r, m, feetAt(50, 1, 10))
		}
		if st, err := r.run(m, 3000); st != Done || err != nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
	}
}

// lost is a Mine far from a quarry that is still there.
func lost(t *testing.T, x float32, opts ...MineOption) (*rig, *Mine, simWorld, *capture) {
	t.Helper()
	w, area := yard()
	w.platform(64, 127, 0, 63)
	r := withPickaxe(newRig(t, w, feetAt(x, 1, 10)))
	log := &capture{}
	opts = append([]MineOption{InArea(area), Reporting(WithLogger(log))}, opts...)
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, opts...).(*Mine)
	return r, m, w, log
}

// walks steps a Mine until it sets off back to the work or gives up.
func walks(t *testing.T, r *rig, m *Mine) bool {
	t.Helper()
	for i := 0; i < 500; i++ {
		st, _ := m.Step(context.Background(), r)
		if m.phase == mReturn {
			return true
		}
		if st != Running {
			return false
		}
	}
	t.Fatalf("neither walking nor failed, phase %d", m.phase)
	return false
}

func TestMineStartReturnGates(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set  func(*Mine)
		want bool
	}{
		"lost":                {func(*Mine) {}, true},
		"holding on a pillar": {func(m *Mine) { m.hold = true }, false},
		"seeking":             {func(m *Mine) { m.seek = &seeker{} }, false},
		"already walked":      {func(m *Mine) { m.returned = true }, false},
		"walking spent":       {func(m *Mine) { m.returnSpent = returnTicks }, false},
		"logs near a climber": {func(m *Mine) { m.climb, m.nearest = maxPillar, 8 }, false},
		"climber far off":     {func(m *Mine) { m.climb, m.nearest = maxPillar, noneSeen }, true},
	} {
		_, m, _, _ := lost(t, 50)
		c.set(m)
		if got := m.startReturn(); got != c.want {
			t.Errorf("%s: startReturn = %v, want %v", name, got, c.want)
		}
	}
}

func TestMineWalksBackOnlyWithinReason(t *testing.T) {
	t.Parallel()
	spot := protocol.BlockPos{8, 1, 10}
	for name, c := range map[string]struct {
		x    float32
		set  func(*Mine)
		want bool
	}{
		"area within the cap": {100, func(*Mine) {}, true},
		"area beyond the cap": {115, func(*Mine) {}, false},
		"old spot within cap": {100, func(m *Mine) { m.area, m.spot = nil, &spot }, true},
		"old spot beyond cap": {115, func(m *Mine) { m.area, m.spot = nil, &spot }, false},
		"no area and no spot": {50, func(m *Mine) { m.area = nil }, false},
		"every block ruled out": {50, func(m *Mine) {
			for x := int32(8); x <= 12; x++ {
				for y := int32(1); y <= 3; y++ {
					for z := int32(8); z <= 12; z++ {
						m.skip[protocol.BlockPos{x, y, z}] = true
					}
				}
			}
		}, false},
	} {
		r, m, _, _ := lost(t, c.x)
		c.set(m)
		if got := walks(t, r, m); got != c.want {
			t.Errorf("%s: walks = %v, want %v", name, got, c.want)
		}
	}
}

// The cell last worked from is tried before any search, and only while a block
// is still in reach of it.
func TestMineGoesBackToWhereItWorkedBeforeSearching(t *testing.T) {
	t.Parallel()
	r, m, w, _ := lost(t, 50)
	spot := protocol.BlockPos{8, 1, 10}
	m.spot = &spot
	if !walks(t, r, m) || m.dest != spot {
		t.Fatalf("walking to %v, want the spot %v", m.dest, spot)
	}
	r, m, w, _ = lost(t, 50)
	stale := protocol.BlockPos{3, 1, 40}
	m.spot = &stale
	if !walks(t, r, m) || m.dest == stale || !w.inArea(m.dest) {
		t.Fatalf("walking to %v, want a cell by the quarry", m.dest)
	}
}

// A short retreat leaves the quarry inside what the unit looks at, but with
// buried stone nearer than it.
func TestMineWalksBackAfterAShortRetreatOverBuriedStone(t *testing.T) {
	t.Parallel()
	for _, x := range []float32{19, 23} {
		w, _ := yard()
		buried(w)
		area := Area{Min: protocol.BlockPos{8, -12, 8}, Max: protocol.BlockPos{50, 3, 12}}
		r := withPickaxe(newRig(t, w, feetAt(x, 1, 10)))
		m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area))
		if st, err := r.run(m, 3000); st != Done || err != nil {
			t.Errorf("from x %v: status %v, err %v", x, st, err)
		}
	}
}

// A closed cave beside buried stone has a cell to work from that no walk gets to.
func TestMineTriesAnotherCellWhenOneCannotBeReached(t *testing.T) {
	t.Parallel()
	w, _ := yard()
	buried(w)
	w.fill("air", 44, -7, 10, 45, -6, 10)
	area := Area{Min: protocol.BlockPos{8, -12, 8}, Max: protocol.BlockPos{50, 3, 12}}
	r := withPickaxe(newRig(t, w, feetAt(50, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area))
	mine := m.(*Mine)
	if !walks(t, r, mine) || mine.dest.Y() >= 0 {
		t.Fatalf("set off for %v, want the cave first", mine.dest)
	}
	if st, err := r.run(m, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestMineTriesOnlyAFewCells(t *testing.T) {
	t.Parallel()
	r, m, w, _ := lost(t, 50)
	w.fill("bedrock", 30, 1, 0, 30, 6, 63)
	if st, _ := r.run(m, 500); st != Failed {
		t.Fatalf("status %v", st)
	}
	if len(m.tried) != maxReturnTries {
		t.Errorf("tried %d cells, want %d", len(m.tried), maxReturnTries)
	}
}

func (w simWorld) inArea(c protocol.BlockPos) bool {
	return c.X() >= 4 && c.X() <= 16 && c.Z() >= 4 && c.Z() <= 16
}

type countingWorld struct {
	simWorld
	n *int
}

func (w countingWorld) Block(p protocol.BlockPos) (string, bool) {
	*w.n++
	return w.simWorld.Block(p)
}

// The unit can neither move nor fight while a tick is being worked out.
func TestMineSearchesALargeAreaAShareAtATime(t *testing.T) {
	t.Parallel()
	sim := flatWorld(72)
	sim.fill("dirt", 0, -2, 0, 71, 0, 71)
	sim.fill("stone", 0, -15, 0, 63, -3, 63)
	sim.fill("stone", 9, 1, 9, 11, 2, 11)
	n := 0
	w := countingWorld{sim, &n}
	area := Area{Min: protocol.BlockPos{0, -12, 0}, Max: protocol.BlockPos{63, 3, 63}}
	r := withPickaxe(newRig(t, sim, feetAt(50, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area)).(*Mine)
	most, ticks := 0, 0
	for i := 0; i < 2000 && m.phase != mReturn; i++ {
		searching, before := m.phase == mSearch, n
		stepN(t, r, m, 1)
		if searching && m.phase != mFind {
			most, ticks = max(most, n-before), ticks+1
		}
	}
	if m.phase != mReturn {
		t.Fatalf("still in phase %d", m.phase)
	}
	// One cell's check may run past the budget.
	if limit := searchBudget + len(reachOffsets(0)) + standableLookups; most > limit || ticks < 2 {
		t.Errorf("%d lookups in the worst of %d ticks, want at most %d over several", most, ticks, limit)
	}
}

// A pillar is not somewhere to walk back to; its foot is.
func TestMineKeepsItsSpotWhileHoldingAPillar(t *testing.T) {
	t.Parallel()
	r, m, _, _ := lost(t, 7)
	spot := protocol.BlockPos{3, 1, 3}
	m.spot, m.hold = &spot, true
	for i := 0; i < 400 && len(m.cut) == 0; i++ {
		stepN(t, r, m, 1)
	}
	if len(m.cut) == 0 || *m.spot != spot {
		t.Errorf("cut %d, spot %v, want %v kept", len(m.cut), *m.spot, spot)
	}
}

func TestMineWalkBackSpendsABoundedBudget(t *testing.T) {
	t.Parallel()
	r, m, _, _ := lost(t, 50)
	if !walks(t, r, m) {
		t.Fatal("did not set off")
	}
	stepN(t, r, m, 5)
	if m.phase != mReturn || m.returnSpent != 5 {
		t.Fatalf("phase %d, spent %d after 5 ticks of walking", m.phase, m.returnSpent)
	}
	m.returnSpent = returnTicks
	before := r.Pose().Feet
	st, err := r.run(m, 2)
	if st != Failed || err == nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.Pose().Feet; got.Sub(before).Len() > 0.5 {
		t.Errorf("walked on with the budget spent, to %v", got)
	}
}

func TestMineBreakingABlockRenewsTheWalk(t *testing.T) {
	t.Parallel()
	for _, hold := range []bool{false, true} {
		r, m, _, _ := lost(t, 7)
		m.returned, m.walkLogged, m.returnSpent, m.hold = true, true, 100, hold
		m.tried = []protocol.BlockPos{{40, 1, 40}}
		for i := 0; i < 400 && len(m.cut) == 0; i++ {
			stepN(t, r, m, 1)
		}
		if len(m.cut) == 0 || m.returned || m.walkLogged || m.returnSpent != 0 || len(m.tried) != 0 {
			t.Errorf("hold %v: cut %d, returned %v, logged %v, spent %d, tried %v", hold, len(m.cut), m.returned, m.walkLogged, m.returnSpent, m.tried)
		}
	}
}

// Every way round the walk must pass through a tick, so that a run of failures
// ends instead of holding the unit.
func TestMineGivesUpOnABlockedWayBack(t *testing.T) {
	t.Parallel()
	r, m, w, log := lost(t, 50)
	w.fill("bedrock", 30, 1, 0, 30, 6, 63)
	if st, _ := r.run(m, 500); st != Failed {
		t.Fatalf("status %v", st)
	}
	wantSourceLog(t, log, whyTooFar, "mine_walk_back", "mine_no_source")
}

func TestMineLogsTheWalkBackOnceHoweverOftenItIsBrokenUp(t *testing.T) {
	t.Parallel()
	r, m, _, log := lost(t, 50)
	stepN(t, r, m, 5)
	for i := 0; i < 3; i++ {
		carry(r, m, feetAt(50, 1, 10))
		stepN(t, r, m, 5)
	}
	if len(log.lines) != 1 || log.lines[0].event != "mine_walk_back" {
		t.Fatalf("logged %v", log.lines)
	}
}

func TestMineSaysWhenNoBlockCanBeStoodAt(t *testing.T) {
	t.Parallel()
	w, _ := yard()
	w.fill("air", 9, 1, 9, 11, 2, 11)
	buried(w)
	area := Area{Min: protocol.BlockPos{8, -12, 8}, Max: protocol.BlockPos{12, 3, 12}}
	r := withPickaxe(newRig(t, w, feetAt(10, 1, 10)))
	log := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0, InArea(area), Reporting(WithLogger(log)))
	if st, _ := r.run(m, 100); st != Failed {
		t.Fatalf("status %v", st)
	}
	wantSourceLog(t, log, whyNoWay, "mine_no_source")
}

func TestMineSaysWhenItsAreaHasNotArrived(t *testing.T) {
	t.Parallel()
	sim, area := yard()
	r := withPickaxe(newRig(t, sim, feetAt(50, 1, 10)))
	w := &lateWorld{simWorld: sim, r: r, after: -1}
	log := &capture{}
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0, InArea(area), Reporting(WithLogger(log)))
	if st, _ := r.run(m, chunkWaitTicks+100); st != Failed {
		t.Fatalf("status %v", st)
	}
	wantSourceLog(t, log, whyNotLoaded, "mine_no_source")
}

// highGrove is two trunks whose only logs need a pillar.
func highGrove(t *testing.T, feet float32, inArea bool) (*rig, *Fell, *capture) {
	t.Helper()
	w := flatWorld(64)
	w.fill("air", 0, 7, 0, 63, 12, 63)
	for _, x := range []int32{9, 13} {
		w.fill("oak_log", x, 7, 10, x, 7, 10)
	}
	area := Area{Min: protocol.BlockPos{6, 1, 8}, Max: protocol.BlockPos{16, 9, 12}}
	r := newRig(t, w, feetAt(feet, 1, 10))
	r.give(0, idAxe, 1)
	r.give(1, idDirt, 8)
	log := &capture{}
	opts := []MineOption{Reporting(WithLogger(log))}
	if inArea {
		opts = append(opts, InArea(area))
	}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 2, 0, opts, WithLogger(log)).(*Fell)
	return r, f, log
}

func TestFellWalksBackForHighLogsEachTimeItIsCarriedOff(t *testing.T) {
	t.Parallel()
	r, f, log := highGrove(t, 50, true)
	for i := 0; i < 2000 && !(len(f.Cut()) == 1 && f.phase == fWalk); i++ {
		stepN(t, r, f, 1)
	}
	if len(f.Cut()) != 1 {
		t.Fatalf("cut %d logs before the second loss", len(f.Cut()))
	}
	carry(r, f, feetAt(50, 1, 10))
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	walks, gaveUp := 0, 0
	for _, l := range log.lines {
		switch l.event {
		case "mine_walk_back":
			walks++
		case "mine_no_source":
			gaveUp++
		}
	}
	if walks != 2 || gaveUp != 0 {
		t.Errorf("walked back %d times and logged %d failures, want 2 and none", walks, gaveUp)
	}
}

func TestFellLogsTheFailureOnlyWhenItGivesUp(t *testing.T) {
	t.Parallel()
	r, f, log := highGrove(t, 50, true)
	r.give(1, idDirt, 0)
	if st, _ := r.run(f, 3000); st != Failed {
		t.Fatalf("status %v", st)
	}
	n := 0
	for _, l := range log.lines {
		if l.event == "mine_no_source" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("logged mine_no_source %d times, want once", n)
	}
}

// With no area, the foot of the last pillar is where the work was.
func TestFellWithNoAreaWalksBackToItsPillar(t *testing.T) {
	t.Parallel()
	r, f, _ := highGrove(t, 5, false)
	for i := 0; i < 2000 && !(len(f.Cut()) == 1 && f.phase == fWalk); i++ {
		stepN(t, r, f, 1)
	}
	carry(r, f, feetAt(50, 1, 10))
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// The block under the feet is never one to walk to a cell for.
func TestReachOffsetsLeaveOutTheFloorUnderfoot(t *testing.T) {
	t.Parallel()
	for _, o := range reachOffsets(0) {
		if o == (protocol.BlockPos{0, -1, 0}) {
			t.Fatal("the block under the feet counts as in reach")
		}
	}
}

// The ground the unit works at is tried before a nearer cave under it.
func TestMinePrefersTheHeightItWorksAt(t *testing.T) {
	t.Parallel()
	w, _ := yard()
	buried(w)
	w.fill("air", 26, -7, 10, 27, -6, 10)
	area := Area{Min: protocol.BlockPos{8, -12, 8}, Max: protocol.BlockPos{50, 3, 12}}
	r := withPickaxe(newRig(t, w, feetAt(32, 1, 10)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 8, 0, InArea(area)).(*Mine)
	if !walks(t, r, m) || m.dest.Y() < 1 {
		t.Fatalf("set off for %v, want a cell on the surface", m.dest)
	}
}

// Carried off again before a block breaks, the unit walks back again.
func TestMineWalksBackAgainAfterAnotherFightOnArrival(t *testing.T) {
	t.Parallel()
	r, m, _, _ := lost(t, 50)
	if !walks(t, r, m) {
		t.Fatal("did not set off")
	}
	for i := 0; i < 600 && m.phase == mReturn; i++ {
		stepN(t, r, m, 1)
	}
	if !m.returned || len(m.cut) != 0 {
		t.Fatalf("not just arrived: returned %v, cut %d", m.returned, len(m.cut))
	}
	carry(r, m, feetAt(50, 1, 10))
	if !walks(t, r, m) {
		t.Fatal("did not set off again")
	}
}

// Another unit in the same quarry can take the block being walked to.
func TestMinePicksTheNextBlockWhenTheOneItWalksToIsGone(t *testing.T) {
	t.Parallel()
	r, m, w, _ := lost(t, 50)
	m.qty = 2
	w.fill("stone", 9, 1, 40, 10, 1, 41)
	area := Area{Min: protocol.BlockPos{8, 1, 8}, Max: protocol.BlockPos{12, 3, 42}}
	m.area = &area
	if !walks(t, r, m) || m.dest.Z() > 20 {
		t.Fatalf("set off for %v, want the near quarry", m.dest)
	}
	w.fill("air", 9, 1, 9, 11, 2, 11)
	if st, err := r.run(m, 3000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// A search half done when a fight starts was measured from the wrong place.
func TestMineSearchesAfreshAfterAFight(t *testing.T) {
	t.Parallel()
	w := flatWorld(64)
	w.fill("stone", 3, 1, 32, 4, 1, 33)
	w.fill("stone", 61, 1, 32, 62, 1, 33)
	area := Area{Min: protocol.BlockPos{0, -8, 0}, Max: protocol.BlockPos{63, 3, 63}}
	r := withPickaxe(newRig(t, w, feetAt(34, 1, 32)))
	m := NewMineBlockWith(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0, InArea(area)).(*Mine)
	stepN(t, r, m, 2)
	if m.phase != mSearch || m.search == nil {
		t.Fatalf("phase %d, want a search under way", m.phase)
	}
	carry(r, m, feetAt(30, 1, 32))
	if !walks(t, r, m) || m.dest.X() > 30 {
		t.Fatalf("set off for %v, want the quarry nearer the new place", m.dest)
	}
}
