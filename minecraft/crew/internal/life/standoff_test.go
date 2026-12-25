package life

import (
	"context"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

// nightBuilder is a unit with a tool but no weapon or armour, at night, which
// the baseline has give ground instead of fighting.
func nightBuilder(t *testing.T) *rig {
	t.Helper()
	r := baselineRig(t, start, nil)
	r.night()
	r.give(0, 312, 1)
	return r
}

// walkTo drives a walk as the runner does: stepped while nothing is to be
// fought, and resumed after a fight. It reports whether the walk arrived and
// with what error it ended.
func (r *rig) walkTo(goal protocol.BlockPos, ticks int) (arrived bool, err error) {
	r.t.Helper()
	walk := skill.NewNavigate(r.w, r.tracker.Snapshot, goal, 1)
	interrupted := false
	for range ticks {
		snap := r.tracker.Snapshot()
		if r.l.Engaged(r.a.Pose(), snap) {
			interrupted = true
			if err := r.l.Fight(context.Background(), r.a, snap); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if interrupted {
			walk.(skill.Resumer).Resume()
			interrupted = false
		}
		switch st, err := walk.Step(context.Background(), r.a); st {
		case skill.Done:
			return true, nil
		case skill.Failed:
			return false, err
		}
	}
	return false, nil
}

// trench digs a pit three deep, too deep to climb and shallow enough to drop
// into unhurt, across x from..to.
func (r *rig) trench(from, to int32) {
	for x := from; x <= to; x++ {
		for z := int32(18); z <= 22; z++ {
			for y := int32(-2); y <= 0; y++ {
				r.w.over[protocol.BlockPos{x, y, z}] = "air"
			}
			r.w.over[protocol.BlockPos{x, -3, z}] = "stone"
		}
	}
}

func TestAWalkPastAShooterThatStaysPutDoesNotAlternateForEver(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*rig)
		at    mgl32.Vec3
	}{
		{"on the same ground", func(*rig) {}, mgl32.Vec3{27.7, 1, 20.5}},
		{"down in a trench", func(r *rig) { r.trench(26, 29) }, mgl32.Vec3{27.5, -2, 20.5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nightBuilder(t)
			tc.setup(r)
			r.spawn(50, "minecraft:skeleton", tc.at)
			arrived, err := r.walkTo(protocol.BlockPos{23, 1, 20}, 1200)
			if !arrived {
				t.Errorf("the walk never arrived: %v", err)
			}
			if n := r.times("defend_started"); n > breakOffLimit {
				t.Errorf("%d defences against a shooter that never came, want at most %d", n, breakOffLimit)
			}
			if n := len(r.out.attacks()); n != 0 {
				t.Errorf("%d blows from a unit with no weapon", n)
			}
		})
	}
}

// standOff has the unit give ground to the same shooter until it stops
// counting it as a threat.
func standOff(t *testing.T, r *rig) {
	t.Helper()
	r.spawn(50, "minecraft:skeleton", mgl32.Vec3{27.7, 1, 20.5})
	if arrived, err := r.walkTo(protocol.BlockPos{23, 1, 20}, 1200); !arrived {
		t.Fatalf("the walk never arrived: %v", err)
	}
	r.run(graceTicks + 1)
	if r.step() {
		t.Fatal("still engaged with a shooter it walked past")
	}
}

func TestAShooterStandingOffIsAThreatAgainWhenItHitsTheUnit(t *testing.T) {
	r := nightBuilder(t)
	standOff(t, r)
	r.hurt()
	if !r.step() {
		t.Error("the unit ignored the shooter that hit it")
	}
}

func TestAShooterStandingOffIsAThreatAgainWithinReach(t *testing.T) {
	r := nightBuilder(t)
	standOff(t, r)
	r.moveTo(50, r.feet().Add(mgl32.Vec3{2, 0, 0}))
	if !r.step() {
		t.Error("the unit ignored a shooter beside it")
	}
}

func TestAHurtUnitWaitsOutAShooterInsteadOfWalkingPastIt(t *testing.T) {
	r := nightBuilder(t)
	r.setHealth(5)
	r.spawn(50, "minecraft:skeleton", mgl32.Vec3{27.7, 1, 20.5})
	if arrived, _ := r.walkTo(protocol.BlockPos{23, 1, 20}, 600); arrived {
		t.Error("a unit at low health walked up to the shooter")
	}
	if n := r.times("defend_started"); n > breakOffLimit {
		t.Errorf("%d defences, want it to hold after %d", n, breakOffLimit)
	}
	if d := dist(r.feet(), mgl32.Vec3{27.7, 1, 20.5}); d <= threatRange {
		t.Errorf("waiting %.1f blocks from the shooter, want out of range", d)
	}
}

// hurtWaiting is a unit at low health, with nothing to eat, that has backed off
// from a shooter until it stays put.
func hurtWaiting(t *testing.T) *rig {
	t.Helper()
	r := nightBuilder(t)
	r.setHealth(5)
	r.spawn(50, "minecraft:skeleton", mgl32.Vec3{27.7, 1, 20.5})
	if arrived, _ := r.walkTo(protocol.BlockPos{23, 1, 20}, 600); arrived {
		t.Fatal("a unit at low health walked up to the shooter")
	}
	return r
}

// interrupt has a mob come into range and leave again, which is a fight of its
// own between two stretches of waiting.
func (r *rig) interrupt() {
	r.t.Helper()
	r.spawn(60, "minecraft:zombie", r.feet().Add(mgl32.Vec3{-5.5, 0, 0}))
	r.run(2)
	r.moveTo(60, mgl32.Vec3{1.5, 1, 1.5})
}

func TestAWaitForAShooterEndsAndIsNotStartedAgain(t *testing.T) {
	r := hurtWaiting(t)
	goal := protocol.BlockPos{23, 1, 20}
	if arrived, _ := r.walkTo(goal, fleeHoldTicks-700); arrived {
		t.Fatal("the wait ended early")
	}
	if arrived, err := r.walkTo(goal, 900); !arrived {
		t.Fatalf("the unit was still held after %d ticks: %v", fleeHoldTicks+800, err)
	}
	r.interrupt()
	r.run(graceTicks + 1)
	if r.step() {
		t.Error("the unit waited on the same shooter a second time")
	}
	r.hurt()
	if !r.step() {
		t.Error("the unit ignored the shooter that hit it after its wait")
	}
}

func TestAnInterruptedWaitDoesNotStartOver(t *testing.T) {
	r := hurtWaiting(t)
	r.run(2000)
	r.interrupt()
	if arrived, err := r.walkTo(protocol.BlockPos{23, 1, 20}, fleeHoldTicks-2000); !arrived {
		t.Errorf("the fight in between began the wait again: %v", err)
	}
}

// Eating is what lets the unit heal, and healing is what ends the wait.
func TestAUnitWaitingOutAShooterStillEats(t *testing.T) {
	r := nightBuilder(t)
	r.setHealth(5)
	r.setHunger(12)
	r.give(1, idBread, 3)
	r.spawn(50, "minecraft:skeleton", mgl32.Vec3{27.7, 1, 20.5})
	r.walkTo(protocol.BlockPos{23, 1, 20}, 600)
	if r.uses() == 0 {
		t.Error("a hungry unit never ate while it waited")
	}
}

func TestOnlyAShooterIsLeftStanding(t *testing.T) {
	r := nightBuilder(t)
	z := mgl32.Vec3{27.7, 1, 20.5}
	r.spawn(50, "minecraft:zombie", z)
	if arrived, _ := r.walkTo(protocol.BlockPos{23, 1, 20}, 600); arrived {
		t.Error("the unit walked past a zombie it had no weapon for")
	}
}

func TestAShooterIsLeftStandingAfterThreeBreakOffs(t *testing.T) {
	r := nightBuilder(t)
	standOff(t, r)
	if n := r.times("defend_started"); n != 3 || r.l.breakOffs[50] != 3 {
		t.Errorf("left after %d defences and %d break-offs, want 3 of each", n, r.l.breakOffs[50])
	}
}

func TestAHurtUnitIsNotCorneredByTheFightsInOneWait(t *testing.T) {
	r := hurtWaiting(t)
	r.w.size = 400
	shooterStays := func() { r.moveTo(50, r.feet().Add(mgl32.Vec3{7, 0, 0})) }
	visit := func(ticks int) {
		for range ticks {
			shooterStays()
			r.moveTo(60, r.feet().Add(mgl32.Vec3{0, 0, -5}))
			r.run(1)
		}
	}
	r.spawn(60, "minecraft:zombie", mgl32.Vec3{300, 1, 300})
	for i := range 30 {
		visit(10)
		r.moveTo(60, mgl32.Vec3{300, 1, 300})
		for range graceTicks + 2 {
			shooterStays()
			r.run(1)
		}
		if !r.l.waiting {
			t.Fatalf("the wait was lost after visit %d", i)
		}
	}
	visit(1)
	if r.l.target.ID != 60 || r.l.mode != modeRetreat {
		t.Errorf("target %d, mode %s against a mob at low health, want a retreat from it", r.l.target.ID, modeName(r.l.mode))
	}
}

// Most drowned are melee, and the unit cannot see which hold a trident.
func TestAHurtUnitKeepsBackingOffADrowned(t *testing.T) {
	r := nightBuilder(t)
	r.setHealth(5)
	r.spawn(50, "minecraft:drowned", mgl32.Vec3{27.7, 1, 20.5})
	r.walkTo(protocol.BlockPos{23, 1, 20}, 600)
	r.moveTo(50, r.feet().Add(mgl32.Vec3{5, 0, 0}))
	r.run(1)
	if r.l.target.ID != 50 || r.l.mode != modeRetreat {
		t.Errorf("target %d, mode %s against a drowned at low health, want a retreat from it", r.l.target.ID, modeName(r.l.mode))
	}
}

func (r *rig) waitEnds() (reasons []string) {
	for _, l := range r.log.lines {
		if l.event == "defend_wait_ended" {
			reasons = append(reasons, l.fields["reason"].(string))
		}
	}
	return reasons
}

func TestAWaitTheShooterSteppedOutOfIsTakenUpAgain(t *testing.T) {
	r := hurtWaiting(t)
	at := r.feet()
	r.run(100)
	r.moveTo(50, at.Add(mgl32.Vec3{8.3, 0, 0}))
	if r.step() {
		t.Fatal("still held with the shooter out of range")
	}
	r.moveTo(50, at.Add(mgl32.Vec3{5.5, 0, 0}))
	if !r.step() {
		t.Fatal("the wait was not taken up again")
	}
	if arrived, err := r.walkTo(protocol.BlockPos{23, 1, 20}, fleeHoldTicks-100); !arrived {
		t.Errorf("held for more than the total on one shooter: %v", err)
	}
	if got, want := r.waitEnds(), []string{"left", "limit"}; !slices.Equal(got, want) {
		t.Errorf("waits ended for %v, want %v", got, want)
	}
}

func TestAShooterHoveringAtTheLineDoesNotStartAndStopTheUnit(t *testing.T) {
	r := hurtWaiting(t)
	at := r.feet()
	to := func(d float32) bool {
		r.moveTo(50, at.Add(mgl32.Vec3{d, 0, 0}))
		return r.step()
	}
	to(8.3)
	for range 20 {
		if to(7.9) || to(8.3) {
			t.Fatal("a wait was taken up by a shooter at the outer line")
		}
	}
	if !to(5.5) || !to(7.9) {
		t.Error("a wait taken up again did not last to the outer line")
	}
}

// broken is the blocks the unit has started to break, in order.
func (r *rig) broken() (cells []protocol.BlockPos) {
	for _, in := range r.out.inputs() {
		acts, ok := in.BlockActions.Value()
		if !ok || !in.InputData.Load(packet.InputFlagPerformBlockActions) {
			continue
		}
		for _, b := range acts {
			if b.Action == protocol.PlayerActionStartBreak {
				cells = append(cells, b.BlockPos)
			}
		}
	}
	return cells
}

// walledIn is a hurt unit that waited on a shooter and has since walled itself
// in for the night, the shooter having gone off from where it stood.
func walledIn(t *testing.T) (*rig, mgl32.Vec3) {
	t.Helper()
	r := hurtWaiting(t)
	r.l.cfg.Wander = false
	at := r.feet()
	r.moveTo(50, at.Add(mgl32.Vec3{20, 0, 0}))
	r.step()
	cell := cellOf(at)
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			for dy := int32(0); dy <= 2; dy++ {
				if dx != 0 || dz != 0 || dy == 2 {
					r.w.over[protocol.BlockPos{cell.X() + dx, cell.Y() + dy, cell.Z() + dz}] = "stone"
				}
			}
		}
	}
	r.l.cfg.NightShelter, r.l.cfg.World = true, hashWorld{r.w}
	r.run(100)
	if r.l.night.visit == nil {
		t.Fatal("no shelter under way")
	}
	return r, at
}

// Getting up to wait would open the room the unit has walled itself into.
func TestALapsedWaitIsNotTakenUpFromTheShelter(t *testing.T) {
	r, at := walledIn(t)
	before := len(r.broken())
	r.moveTo(50, at.Add(mgl32.Vec3{5.5, 0, 0}))
	r.run(20)
	if n := len(r.broken()) - before; r.l.waiting || n != 0 {
		t.Errorf("waiting %v, %d blocks broken after the shooter came back", r.l.waiting, n)
	}
}

// A fight at the door opens the room, and waiting would leave it open.
func TestNoWaitKeepsAUnitFromTheShelterAFightOpened(t *testing.T) {
	r, at := walledIn(t)
	// The shelter has to be able to put a block back, which takes hands that
	// know the block hashes and what they hold.
	r.a = act.New(r.out, selfID, r.a.Pose(), path.NewSolid(hashWorld{r.w}))
	r.a.ItemNames(itemTable)
	r.give(2, 3, 8)
	r.a.Apply(&packet.InventorySlot{WindowID: 0, Slot: 2, NewItem: protocol.ItemInstance{
		StackNetworkID: 502,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 3}, Count: 8},
	}})
	r.moveTo(50, at.Add(mgl32.Vec3{7, 0, 0}))
	before := len(r.broken())
	r.spawn(60, "minecraft:zombie", at.Add(mgl32.Vec3{-2, 0, 0}))
	r.run(5)
	opened := r.broken()[before:]
	if len(opened) == 0 {
		t.Fatal("the fight did not open the room")
	}
	// The server finishes the break while the fight goes on.
	r.w.over[opened[0]] = "air"
	placed := r.out.uses(2)
	r.moveTo(60, mgl32.Vec3{1.5, 1, 1.5})
	r.run(graceTicks)
	if r.step() || r.l.waiting {
		t.Fatal("the unit is waiting beside the room the fight opened")
	}
	r.run(200)
	if r.out.uses(2) == placed {
		t.Error("the unit never closed the room again")
	}
}

// A unit that walked past while healthy has no wait to take up.
func TestAUnitHurtBesideAShooterItWalkedPastDoesNotStartAWait(t *testing.T) {
	r := nightBuilder(t)
	standOff(t, r)
	r.setHealth(5)
	if r.step() {
		t.Error("the unit stopped for a shooter it had never waited on")
	}
}

func TestAFullTallyKeepsTheShooterItAlreadyHolds(t *testing.T) {
	r := hurtWaiting(t)
	for id := uint64(100); len(r.l.breakOffs) < maxIgnored; id++ {
		r.l.breakOffs[id] = 1
	}
	r.l.ranFrom = 50
	r.l.brokeOff()
	if n := r.l.breakOffs[50]; n != breakOffLimit+1 {
		t.Errorf("the shooter's count is %d, want %d", n, breakOffLimit+1)
	}
}

func TestAHitForgetsTheTimeAlreadyWaited(t *testing.T) {
	r := hurtWaiting(t)
	if r.l.waited[50] == 0 {
		t.Fatal("nothing waited yet")
	}
	r.hurt()
	r.step()
	if n := r.l.waited[50]; n != 0 {
		t.Errorf("%d ticks still counted against a shooter that hit the unit", n)
	}
}

// Each on its own clock, shooters in turn would hold the unit for good.
func TestShootersThatHoldTheUnitTogetherShareOneClock(t *testing.T) {
	r := hurtWaiting(t)
	r.spawn(51, "minecraft:skeleton", r.feet().Add(mgl32.Vec3{-7, 0, 0}))
	r.l.breakOffs[51] = breakOffLimit
	r.step()
	if a, b := r.l.waited[50], r.l.waited[51]; a != b {
		t.Errorf("clocks at %d and %d, want one", a, b)
	}
}

// A mob the unit gave up on was not got clear of.
func TestAFightGivenUpIsNotABreakOff(t *testing.T) {
	r := hurtWaiting(t)
	r.l.ranFrom, r.l.endReason = 50, endNoPath
	r.l.brokeOff()
	if n := r.l.breakOffs[50]; n != breakOffLimit {
		t.Errorf("the shooter's count is %d, want %d", n, breakOffLimit)
	}
}

func TestResetForgetsTheShootersLeftStanding(t *testing.T) {
	r := hurtWaiting(t)
	if len(r.l.breakOffs) == 0 || len(r.l.waited) == 0 {
		t.Fatal("nothing to forget")
	}
	r.l.Reset()
	if len(r.l.breakOffs) != 0 || len(r.l.waited) != 0 || r.l.waiting {
		t.Errorf("kept break-offs %v, waits %v, waiting %v", r.l.breakOffs, r.l.waited, r.l.waiting)
	}
}

func TestAChaseNeverDropsWhereTheUnitCannotClimbBack(t *testing.T) {
	r := baselineRig(t, start, nil)
	r.trench(23, 26)
	r.spawn(50, "minecraft:skeleton", mgl32.Vec3{24.5, -2, 20.5})
	r.run(200)
	if y := r.feet().Y(); y < 1 {
		t.Fatalf("the unit followed the mob down to height %v", y)
	}
	if arrived, err := r.walkTo(protocol.BlockPos{20, 1, 26}, 400); !arrived {
		t.Errorf("no way on after the defence: %v", err)
	}
}

func TestAChaseStillStepsDownWhereTheUnitCanClimbBack(t *testing.T) {
	r := baselineRig(t, start, nil)
	r.trench(23, 26)
	// Steps up out of the pit on the near side.
	r.w.over[protocol.BlockPos{23, -2, 20}] = "stone"
	r.w.over[protocol.BlockPos{23, -1, 20}] = "stone"
	r.w.over[protocol.BlockPos{24, -2, 20}] = "stone"
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{25.5, -2, 20.5})
	r.run(200)
	if len(r.out.attacks()) == 0 {
		t.Error("the unit never reached a mob it could walk down to and back from")
	}
}

// The steps out are too far along the pit for the short search to reach them.
func TestAChaseDoesNotDropWhereTheWayBackIsTooLongToSearch(t *testing.T) {
	r := baselineRig(t, start, nil)
	r.w.size = 200
	for z := int32(18); z <= 120; z++ {
		for x := int32(23); x <= 26; x++ {
			for y := int32(-2); y <= 0; y++ {
				r.w.over[protocol.BlockPos{x, y, z}] = "air"
			}
			r.w.over[protocol.BlockPos{x, -3, z}] = "stone"
		}
	}
	for _, p := range []protocol.BlockPos{{23, -2, 120}, {23, -1, 120}, {24, -2, 120}} {
		r.w.over[p] = "stone"
	}
	from, goal := cellOf(r.feet()), protocol.BlockPos{24, -2, 20}
	if _, err := path.Find(r.w, goal, from, 0); err != nil {
		t.Fatalf("the pit has no way out at all: %v", err)
	}
	if r.l.wayBack(from, goal) {
		t.Error("a way back past the search limit counted")
	}
}

// Two deep is already more than a jump climbs.
func TestADropOfTwoNeedsAWayBack(t *testing.T) {
	r := baselineRig(t, start, nil)
	r.raise(23, -1, 18, 26, 0, 22, "air")
	if r.l.wayBack(cellOf(r.feet()), protocol.BlockPos{24, -1, 20}) {
		t.Error("a pit two deep counted as one with a way back")
	}
}

func TestAWarriorIsNotHeldToTheWayBackCheck(t *testing.T) {
	r := creeperRig(t, "striker", "creeper/backoff", nil)
	r.trench(23, 26)
	r.spawn(creeperID, "minecraft:creeper", mgl32.Vec3{23.4, -2, 20.5})
	r.step()
	if r.l.chase == nil || r.l.ignore[creeperID] != 0 {
		t.Error("a warrior's lunge was refused for want of a way back")
	}
}
