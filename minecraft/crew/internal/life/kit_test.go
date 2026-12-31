package life

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
)

// visit stands in for the withdraw: it walks for a few ticks, then ends the
// way the test says, optionally stocking the unit as the chest would.
type visit struct {
	r       *rig
	ticks   int
	failure error
	stock   func()
	stepped int
	stopped int
	weapon  bool
	food    int
	full    bool
}

func (v *visit) Full() bool { return v.full }

func (v *visit) Name() string                { return "withdraw_chest" }
func (v *visit) Ready(belief.Snapshot) error { return nil }
func (v *visit) Stop(skill.Actuator)         { v.stopped++ }
func (v *visit) Step(_ context.Context, a skill.Actuator) (skill.Status, error) {
	v.stepped++
	if v.stepped <= v.ticks {
		return skill.Running, v.r.l.still(a)
	}
	if v.failure != nil {
		return skill.Failed, v.failure
	}
	if v.stock != nil {
		v.stock()
	}
	return skill.Done, nil
}

func kitRig(t *testing.T) (*rig, *[]*visit) {
	t.Helper()
	cfg := defaults
	cfg.Kit = &Kit{Chest: protocol.BlockPos{30, 0, 30}, Food: 6}
	r := newRig(t, cfg, start)
	visits := &[]*visit{}
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, ticks: 5, weapon: weapon, food: food}
		v.stock = func() { r.give(0, idStoneSwrd, 1); r.give(1, idBread, 6) }
		*visits = append(*visits, v)
		return v
	}
	return r, visits
}

func TestAnUnarmedHungryUnitVisitsTheKitOnceItHasSettled(t *testing.T) {
	r, visits := kitRig(t)
	r.run(kitSettleTicks - 5)
	if len(*visits) != 0 {
		t.Fatal("went to the chest before the inventory could have arrived")
	}
	r.run(60)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d, want 1", len(*visits))
	}
	if v := (*visits)[0]; !v.weapon || v.food != 6 {
		t.Errorf("asked for weapon=%v food=%d, want a weapon and 6 food", v.weapon, v.food)
	}
	if !r.logged("kit_restocked") || r.logged("kit_empty") {
		t.Errorf("log = %+v", r.log.lines)
	}
	r.run(500)
	if len(*visits) != 1 {
		t.Errorf("visits = %d after restocking, want 1", len(*visits))
	}
}

func TestOnlyWhatIsMissingIsAskedFor(t *testing.T) {
	r, visits := kitRig(t)
	r.give(2, idStoneSwrd, 1)
	r.run(kitSettleTicks + 10)
	if len(*visits) != 1 || (*visits)[0].weapon || (*visits)[0].food != 6 {
		t.Fatalf("visits = %+v, want food only", *visits)
	}
}

func TestAnArmedAndFedUnitStaysAway(t *testing.T) {
	r, visits := kitRig(t)
	r.give(2, idStoneSwrd, 1)
	r.give(3, idBread, 4)
	r.run(500)
	if len(*visits) != 0 {
		t.Error("visited the kit with nothing missing")
	}
}

func TestAUnitWithAFullHotbarStaysAway(t *testing.T) {
	r, visits := kitRig(t)
	for slot := 0; slot < 9; slot++ {
		r.give(slot, 3, 64)
	}
	r.give(20, idBread, 10)
	r.run(500)
	if len(*visits) != 0 {
		t.Errorf("visits = %d with no hotbar slot free, want 0", len(*visits))
	}
}

func TestAKitNeverInterruptsATask(t *testing.T) {
	r, _ := kitRig(t)
	snap := r.tracker.Snapshot()
	r.l.tick = kitSettleTicks * 3
	r.l.Tending(snap, true)
	r.l.tick += kitSettleTicks * 3
	if r.l.Tending(snap, true) {
		t.Error("wants the unit while a task is running")
	}
	if !r.l.Tending(snap, false) {
		t.Error("does not want an idle unit that has lacked its kit for a long time")
	}
}

func TestWithoutAKitTheUnitNeverLooksForOne(t *testing.T) {
	r := newRig(t, defaults, start)
	r.run(500)
	if r.l.Tending(r.tracker.Snapshot(), false) {
		t.Error("tending without a kit")
	}
}

func TestAnEmptyKitIsReportedAndBackedOffFor(t *testing.T) {
	t.Parallel()
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 3}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 30)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d", len(*visits))
	}
	var empty *logged
	for i := range r.log.lines {
		if r.log.lines[i].event == "kit_empty" {
			empty = &r.log.lines[i]
		}
	}
	if empty == nil {
		t.Fatalf("no kit_empty in %+v", r.log.lines)
	}
	if got := empty.fields["missing"].([]string); len(got) != 2 {
		t.Errorf("missing = %v, want weapon and food", got)
	}
	r.run(kitEmptyBackoff - 100)
	if len(*visits) != 1 {
		t.Errorf("went back %d times inside the back-off", len(*visits)-1)
	}
	r.run(300)
	if len(*visits) != 2 {
		t.Errorf("visits = %d, want a second try after the back-off", len(*visits))
	}
}

func TestAVisitThatFillsTheHotbarIsReportedAsNoRoom(t *testing.T) {
	r, visits := kitRig(t)
	for slot := 1; slot < 9; slot++ {
		r.give(slot, 3, 64)
	}
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, ticks: 3, weapon: weapon, food: food, full: true}
		v.stock = func() { r.give(0, idStoneSwrd, 1) }
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 30)
	if len(*visits) != 1 {
		t.Fatalf("visits = %d", len(*visits))
	}
	if r.logged("kit_empty") || !r.logged("kit_no_room") {
		t.Errorf("log = %+v, want kit_no_room and no kit_empty", r.log.lines)
	}
}

func TestAFailedVisitIsReportedToTheController(t *testing.T) {
	var got []unitevent.Event
	unitevent.SetSink(func(e unitevent.Event) { got = append(got, e) })
	t.Cleanup(func() { unitevent.SetSink(nil) })
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: errors.New("getting to the chest: walking to the goal: no path")}
		*visits = append(*visits, v)
		return v
	}
	before := testutil.ToFloat64(metricKitFailures.WithLabelValues("kit_no_path"))
	r.run(kitSettleTicks + 30)
	if d := testutil.ToFloat64(metricKitFailures.WithLabelValues("kit_no_path")) - before; d != 1 {
		t.Errorf("kit failure counter rose by %v", d)
	}
	if len(got) != 1 {
		t.Fatalf("reported %d events, want 1", len(got))
	}
	if e := got[0]; e.Kind != "kit_failed" || e.ReasonCode != "kit_no_path" || !strings.Contains(e.Reason, "no path") {
		t.Errorf("event = %+v", e)
	}
}

func TestAFailedVisitIsLoggedWithoutPositionsAndBackedOff(t *testing.T) {
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: errors.New("no chest at the target")}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 30)
	if !r.logged("kit_failed") {
		t.Fatalf("log = %+v", r.log.lines)
	}
	for _, l := range r.log.lines {
		for k := range l.fields {
			if strings.Contains(k, "pos") || k == "x" || k == "y" || k == "z" || k == "chest" {
				t.Errorf("%s logged %q", l.event, k)
			}
		}
	}
	r.run(kitFailBackoff - 100)
	if len(*visits) != 1 {
		t.Errorf("retried %d times inside the back-off", len(*visits)-1)
	}
}

// A chest whose chunk is merely late, as on a cold join, costs the unit
// seconds, not the back-off: after two waits the unit is rearmed well inside
// half a minute of joining.
func TestAUnitRearmsSoonWhileTheKitChestsChunkIsArriving(t *testing.T) {
	r, visits := kitRig(t)
	late := 2
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, weapon: weapon, food: food}
		if late > 0 {
			late--
			// The withdraw itself waits the chunk out before giving up, so
			// a failing visit burns about as long as the back-off after it.
			v.ticks, v.failure = 100, skill.ErrChestChunkNotLoaded
		} else {
			v.ticks = 40
			v.stock = func() { r.give(0, idStoneSwrd, 1); r.give(1, idBread, 6) }
		}
		*visits = append(*visits, v)
		return v
	}
	if used := r.until(600, func() bool { return r.logged("kit_restocked") }); used >= 600 {
		t.Fatalf("not rearmed within %d ticks of joining: log %+v", used, r.log.lines)
	}
	if len(*visits) != 3 {
		t.Errorf("visits = %d, want two waits for the chunk then the re-arm", len(*visits))
	}
}

// Six waits in a row for a chunk that never arrives are each retried soon;
// the seventh is a failure like any other and waits the long back-off, so
// the unit is not kept walking back to a chest that is not coming.
func TestAKitChunkThatNeverLoadsBacksOffAfterSixShortRetries(t *testing.T) {
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: skill.ErrChestChunkNotLoaded}
		*visits = append(*visits, v)
		return v
	}
	// Each short retry costs a three-tick visit plus the short back-off.
	r.until(kitSettleTicks+7*(kitRetryBackoff+3), func() bool { return len(*visits) >= 7 })
	if len(*visits) != 7 {
		t.Fatalf("visits = %d in %d ticks; the short retries must allow six and a seventh", len(*visits), r.ticks)
	}
	for _, l := range r.log.lines {
		if l.event == "kit_failed" && l.fields["error"] != skill.ErrChestChunkNotLoaded.Error() {
			t.Errorf("kit_failed error = %v", l.fields["error"])
		}
	}
	r.run(kitFailBackoff - 100)
	if len(*visits) != 7 {
		t.Errorf("retried %d times inside the long back-off, want 7 visits", len(*visits))
	}
	r.run(300)
	if len(*visits) != 8 {
		t.Errorf("visits = %d, want an eighth try after the back-off", len(*visits))
	}
}

// An open that answered with no window, seen in a crew's first minutes when
// the chest's block is known and in reach, costs the unit close to a minute:
// each miss burns a 310-tick visit plus the five-second retry, so after two
// misses the unit is rearmed about 960 ticks, around 48 s, after joining.
func TestAUnitRearmsSoonWhileTheKitChestDoesNotOpen(t *testing.T) {
	r, visits := kitRig(t)
	late := 2
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, weapon: weapon, food: food}
		if late > 0 {
			late--
			// The withdraw waits out its own answer window and its small
			// drain grace, 310 ticks together, before giving up, so a
			// failing visit burns about as long as the back-off after it.
			v.ticks, v.failure = 310, skill.ErrChestNotOpened
		} else {
			v.ticks = 40
			v.stock = func() { r.give(0, idStoneSwrd, 1); r.give(1, idBread, 6) }
		}
		*visits = append(*visits, v)
		return v
	}
	if used := r.until(1200, func() bool { return r.logged("kit_restocked") }); used >= 1200 {
		t.Fatalf("not rearmed within %d ticks of joining: log %+v", used, r.log.lines)
	}
	if len(*visits) != 3 {
		t.Errorf("visits = %d, want two missed opens then the re-arm", len(*visits))
	}
}

// Six missed opens in a row are each retried soon; the seventh is a failure
// like any other and waits the long back-off, so the unit is not kept walking
// back to a chest that will not answer.
func TestAKitChestThatNeverOpensBacksOffAfterSixShortRetries(t *testing.T) {
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: skill.ErrChestNotOpened}
		*visits = append(*visits, v)
		return v
	}
	// Each short retry costs a three-tick visit plus the short back-off.
	r.until(kitSettleTicks+7*(kitRetryBackoff+3), func() bool { return len(*visits) >= 7 })
	if len(*visits) != 7 {
		t.Fatalf("visits = %d in %d ticks; the short retries must allow six and a seventh", len(*visits), r.ticks)
	}
	for _, l := range r.log.lines {
		if l.event == "kit_failed" && l.fields["error"] != skill.ErrChestNotOpened.Error() {
			t.Errorf("kit_failed error = %v", l.fields["error"])
		}
	}
	r.run(kitFailBackoff - 100)
	if len(*visits) != 7 {
		t.Errorf("retried %d times inside the long back-off, want 7 visits", len(*visits))
	}
	r.run(300)
	if len(*visits) != 8 {
		t.Errorf("visits = %d, want an eighth try after the back-off", len(*visits))
	}
}

// A unit whose work yard is hundreds of blocks from the chest cannot walk
// there: the chunks between are not loaded, the walk outlasts the visit limit,
// and the failed visit holds up its tasks meanwhile.
func TestAUnitFarFromTheKitChestDoesNotSetOutForIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chest protocol.BlockPos
		visit bool
	}{
		{"within reach", protocol.BlockPos{20 + kitReach - 10, 0, 20}, true},
		{"out of reach", protocol.BlockPos{20 + kitReach + 10, 0, 20}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, visits := kitRig(t)
			r.l.cfg.Kit.Chest = tc.chest
			r.run(kitSettleTicks + 200)
			if got := len(*visits) > 0; got != tc.visit {
				t.Errorf("visited = %v, want %v", got, tc.visit)
			}
			if !tc.visit && r.logged("kit_failed") {
				t.Errorf("a visit that never started failed: %+v", r.log.lines)
			}
		})
	}
}

// A chest that keeps failing is asked less and less often, so a unit that can
// never get its kit does not spend its time on visits that cannot end well.
func TestAKitThatKeepsFailingIsTriedLessOften(t *testing.T) {
	t.Parallel()
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: errors.New("getting to the chest: no path")}
		*visits = append(*visits, v)
		return v
	}
	r.until(kitSettleTicks+kitFailBackoff+50, func() bool { return len(*visits) >= 2 })
	if len(*visits) != 2 {
		t.Fatalf("visits = %d, want a second try after the first back-off", len(*visits))
	}
	r.run(2*kitFailBackoff - 100)
	if len(*visits) != 2 {
		t.Errorf("tried a third time after %d ticks, inside the doubled back-off", 2*kitFailBackoff-100)
	}
	r.run(300)
	if len(*visits) != 3 {
		t.Errorf("visits = %d, want a third try after the doubled back-off", len(*visits))
	}
}

// A successful visit forgets the failures before it, so one bad stretch does
// not leave the unit on the longest back-off for good.
func TestASuccessfulVisitResetsTheKitBackoff(t *testing.T) {
	t.Parallel()
	r, visits := kitRig(t)
	fail := 2
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, ticks: 2, weapon: weapon, food: food}
		if fail > 0 {
			fail--
			v.failure = errors.New("getting to the chest: no path")
		} else {
			v.stock = func() {}
		}
		*visits = append(*visits, v)
		return v
	}
	r.until(kitSettleTicks+3*kitFailBackoff+200, func() bool { return len(*visits) >= 3 })
	if len(*visits) != 3 {
		t.Fatalf("visits = %d, want the empty visit after two failures", len(*visits))
	}
	r.run(20)
	if r.l.kit.fails != 0 {
		t.Errorf("fails = %d after a visit that completed, want 0", r.l.kit.fails)
	}
}

func TestAFightStopsAVisitAndItResumesLater(t *testing.T) {
	r, visits := kitRig(t)
	(*visits) = nil
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, ticks: 100, weapon: weapon, food: food}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 10)
	r.spawn(60, "minecraft:zombie", mgl32.Vec3{start.X() + 3, 1, start.Z()})
	if !r.step() {
		t.Fatal("not engaged")
	}
	if (*visits)[0].stopped != 1 {
		t.Errorf("stopped = %d, want the chest closed when the fight began", (*visits)[0].stopped)
	}
	r.l.Apply(&packet.RemoveActor{EntityUniqueID: 60})
	r.run(graceTicks + kitAbortBackoff + 20)
	if len(*visits) < 2 {
		t.Errorf("visits = %d, want a new one after the fight", len(*visits))
	}
}

func TestAVisitThatNeverEndsIsAbandoned(t *testing.T) {
	r, visits := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 1 << 30}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + kitLimit + 50)
	if !r.logged("kit_failed") || (*visits)[0].stopped != 1 {
		t.Errorf("log %+v, stopped %d", r.log.lines, (*visits)[0].stopped)
	}
}

func TestAMealWaitsForAVisitInProgress(t *testing.T) {
	r, visits := kitRig(t)
	r.l.makeKit = func(weapon bool, food int) skill.Skill {
		v := &visit{r: r, ticks: 50}
		*visits = append(*visits, v)
		return v
	}
	r.run(kitSettleTicks + 5)
	r.give(0, idStoneSwrd, 1)
	r.give(1, idBread, 3)
	r.setHunger(3)
	r.run(20)
	if r.uses() != 0 {
		t.Error("started eating with a chest open")
	}
}

func TestTheKitIsSettledOnceNothingMoreIsToBeHad(t *testing.T) {
	r, _ := kitRig(t)
	r.run(kitSettleTicks - 5)
	if r.l.KitSettled() {
		t.Fatal("settled before the visit")
	}
	r.run(60)
	if !r.l.KitSettled() {
		t.Fatal("not settled after restocking")
	}

	r, _ = kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill { return &visit{r: r, ticks: 3} }
	r.run(kitSettleTicks + 30)
	if !r.l.KitSettled() {
		t.Error("an empty kit holds the unit back for good")
	}

	r, _ = kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill { return &visit{r: r, ticks: 3, failure: skill.ErrChestNotOpened} }
	r.run(kitSettleTicks + 30)
	if r.l.KitSettled() {
		t.Error("a failed visit reads as settled")
	}

	bare := newRig(t, defaults, start)
	bare.run(5)
	if !bare.l.KitSettled() {
		t.Error("a unit with no kit has nothing to wait for")
	}
}

func TestAFailedVisitIsNamedUntilOneSucceeds(t *testing.T) {
	t.Parallel()
	r, _ := kitRig(t)
	broken := true
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 3}
		if broken {
			v.failure = skill.ErrChestNotOpened
		} else {
			v.stock = func() { r.give(0, idStoneSwrd, 1); r.give(1, idBread, 6) }
		}
		return v
	}
	r.run(kitSettleTicks + 30)
	if r.l.KitFailure() == "" || r.l.KitSettled() {
		t.Fatalf("failure = %q, settled = %v", r.l.KitFailure(), r.l.KitSettled())
	}
	broken = false
	r.run(kitMaxBackoff)
	if r.l.KitFailure() != "" || !r.l.KitSettled() {
		t.Fatalf("after the retry: failure = %q", r.l.KitFailure())
	}
}

func TestAFailedVisitDoesNotOutlastItsSession(t *testing.T) {
	r, _ := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill { return &visit{r: r, ticks: 3, failure: skill.ErrChestNotOpened} }
	r.run(kitSettleTicks + 30)
	if r.l.KitFailure() == "" {
		t.Fatal("no failure to carry over")
	}
	r.l.Spawn(1)
	if r.l.KitFailure() != "" || r.l.KitBusy() {
		t.Errorf("a new session says failure %q, busy %v", r.l.KitFailure(), r.l.KitBusy())
	}
}

func TestAnAbandonedVisitIsNotStillUnderWay(t *testing.T) {
	for name, abandon := range map[string]func(*rig){
		"fight": func(r *rig) { r.l.stopKit(r.a) },
		"death": func(r *rig) { r.l.Reset() },
	} {
		r, _ := kitRig(t)
		r.l.makeKit = func(bool, int) skill.Skill { return &visit{r: r, ticks: 1000} }
		r.run(kitSettleTicks + 10)
		if !r.l.KitBusy() {
			t.Fatalf("%s: no visit to abandon", name)
		}
		abandon(r)
		if r.l.KitBusy() {
			t.Errorf("%s: the dropped visit still reads as under way", name)
		}
	}
}

// rejected gives every visit of r the failure of a unit beaten to a stack.
func rejected(r *rig, visits *[]*visit) {
	r.l.makeKit = func(bool, int) skill.Skill {
		v := &visit{r: r, ticks: 2, failure: skill.ErrSourceRejected}
		*visits = append(*visits, v)
		return v
	}
}

// waitForSecondVisit is how many ticks after its first visit ends a unit goes
// back to the chest.
func waitForSecondVisit(t *testing.T, seed int64) int {
	t.Helper()
	r, visits := kitRig(t)
	r.l.rng = rand.New(rand.NewSource(seed))
	rejected(r, visits)
	r.until(kitSettleTicks+20, func() bool { return len(*visits) == 1 })
	n := 0
	for ; len(*visits) < 2 && n <= kitFailBackoff; n++ {
		r.step()
	}
	return n
}

func TestARejectedStackIsTriedAgainWithinSecondsAtItsOwnMoment(t *testing.T) {
	waits := map[int]bool{}
	for seed := int64(1); seed <= 5; seed++ {
		n := waitForSecondVisit(t, seed)
		if n < kitRetryBackoff || n > kitRetryBackoff+kitRetrySpread+10 {
			t.Errorf("seed %d: tried again after %d ticks", seed, n)
		}
		waits[n] = true
	}
	if len(waits) < 3 {
		t.Errorf("units sharing a chest would collide again: waits = %v", waits)
	}
}

func TestAStackRejectedEveryTimeEndsOnTheLongWait(t *testing.T) {
	r, visits := kitRig(t)
	rejected(r, visits)
	most := kitSettleTicks + (kitRetryTries+1)*(kitRetryBackoff+kitRetrySpread+5)
	r.run(most)
	if len(*visits) != kitRetryTries+1 {
		t.Fatalf("visits = %d, want the first and %d quick tries", len(*visits), kitRetryTries)
	}
}

// crew-control fails a unit still kitting after three minutes, so a retry that
// waits that long always shows as a failure.
func TestTheLongWaitEndsBeforeTheControllersKitLimit(t *testing.T) {
	const controllerLimit = 3 * 60 * 20
	const visitAndSettle = 20 * 20
	if kitFailBackoff+visitAndSettle > controllerLimit {
		t.Errorf("a failed visit is retried after %d ticks, the limit is %d", kitFailBackoff, controllerLimit)
	}
}

func TestACrowdedKitChestLogsOncePerSpell(t *testing.T) {
	r, _ := kitRig(t)
	r.l.makeKit = func(bool, int) skill.Skill {
		return &visit{r: r, ticks: 3, failure: skill.ErrNoTurn}
	}
	r.run(kitSettleTicks + 1800)
	if n := r.times("kit_failed"); n != 1 {
		t.Fatalf("kit_failed lines = %d, want 1; log = %+v", n, r.log.lines)
	}
}
