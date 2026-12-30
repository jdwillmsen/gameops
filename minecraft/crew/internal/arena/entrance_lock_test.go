package arena

import (
	"errors"
	"maps"
	"strconv"
	"strings"
	"testing"
)

// duringShow runs do once, when the show's lights are partly on.
func duringShow(w *world, do func()) {
	sets := 0
	w.fail = func(cmd string) error {
		if strings.HasPrefix(unguarded(cmd), "setblock") {
			if sets++; sets == 7 {
				do()
			}
		}
		return nil
	}
}

func TestRestoreRefusesAShowThatMayStillBeRunning(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var err error
	duringShow(w, func() {
		mid := w.snapshot()
		err = w.entrance().Restore()
		if !maps.Equal(mid, w.snapshot()) || len(w.structures) == 0 {
			t.Error("a refused restore changed blocks or deleted saves")
		}
	})
	if perr := w.entrance().Play(nil); perr != nil {
		t.Fatal(perr)
	}
	if err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "wait") {
		t.Fatalf("restore of a young lock: %v", err)
	}
	w.assertPutBack(t, before)
}

func TestForcedRestoreOfARunningShow(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var err error
	duringShow(w, func() {
		e := w.entrance()
		e.Force = true
		err = e.Restore()
	})
	perr := w.entrance().Play(func(*Point) {})
	if err != nil {
		t.Fatal(err)
	}
	if perr == nil {
		t.Error("a show taken over must not report success")
	}
	w.assertPutBack(t, before)
}

func TestTakeoverOfAShowThatIsStillRunning(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var err error
	duringShow(w, func() {
		w.gametime += staleTicks + 1
		err = w.entrance().Play(nil)
	})
	perr := w.entrance().Play(func(*Point) {})
	if err != nil {
		t.Fatal(err)
	}
	if perr == nil {
		t.Error("a show taken over must not report success")
	}
	w.assertPutBack(t, before)
}

func TestASaveThatIsGoneIsAFailure(t *testing.T) {
	w, _ := abandoned(t)
	delete(w.structures, showPrefix+"l0")
	e := w.entrance()
	e.Force = true
	if err := e.Restore(); err == nil {
		t.Fatal("a block that could not be put back was reported as back")
	}
	if len(w.objectives) != 1 {
		t.Fatal("the lock must stay")
	}
}

func TestALostOriginReplyRestoresNothing(t *testing.T) {
	w, _ := abandoned(t)
	half := w.snapshot()
	w.drop = func(cmd string) bool {
		return strings.HasPrefix(cmd, "scoreboard players test") && strings.Contains(cmd, "ox ")
	}
	e := w.entrance()
	e.Force = true
	e.Origin.X += 100
	if err := e.Restore(); err == nil {
		t.Fatal("restored without knowing where the show was")
	}
	if !maps.Equal(half, w.snapshot()) {
		t.Fatal("blocks were written at the wrong place")
	}
}

func TestACrashRightAfterAShowLeavesNothingChanged(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	// The world on disk is from the middle of the show, as an autosave can
	// leave it.
	duringShow(w, w.save)
	if err := w.entrance().Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	w.crash()
	if !maps.Equal(before, w.snapshot()) {
		t.Fatal("a crash brought the show's blocks back")
	}
}

func TestACrashInMidShowCanBeUndone(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var onDisk *world
	duringShow(w, func() { onDisk = w.disk })
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	if onDisk == nil || len(onDisk.structures) == 0 || len(onDisk.objectives) != 1 {
		t.Fatal("blocks changed before the saves and the lock were on disk")
	}
	if !maps.Equal(before, onDisk.snapshot()) {
		t.Fatal("the disk copy was taken after blocks changed")
	}
}

func TestNothingIsChangedWhereThereIsNoArena(t *testing.T) {
	o := testOrigin
	for name, spoil := range map[string]func(w *world, e *Entrance){
		"another place":         func(_ *world, e *Entrance) { e.Origin.X += 100 },
		"a hole under the lift": func(w *world, _ *Entrance) { delete(w.blocks, Point{X: o.X + 2, Y: o.Y - 3, Z: o.Z}) },
		"a block over the lift": func(w *world, _ *Entrance) { w.blocks[Point{X: o.X, Y: o.Y + 4, Z: o.Z + 1}] = "stone" },
		"a hole under a light":  func(w *world, _ *Entrance) { delete(w.blocks, LightCells(o)[5]) },
		"a block over a light":  func(w *world, _ *Entrance) { c := LightCells(o)[7]; c.Y++; w.blocks[c] = "stone" },
	} {
		w := newWorld()
		e := w.entrance()
		spoil(w, e)
		before := w.snapshot()
		var at *Point
		calls := 0
		err := e.Play(func(p *Point) { calls++; at = p })
		if err == nil || !strings.Contains(err.Error(), "arena") {
			t.Errorf("%s: err = %v", name, err)
		}
		if w.sentIndex("structure save") >= 0 || !maps.Equal(before, w.snapshot()) {
			t.Errorf("%s: something was saved or changed", name)
		}
		if calls != 1 || at != nil || len(w.objectives) != 0 {
			t.Errorf("%s: calls %d at %v, lock %v", name, calls, at, w.objectives)
		}
	}
}

func TestRestoreLoadsOnlyWhatWasSaved(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	duringShow(w, func() {
		n := len(w.sent)
		e := w.entrance()
		e.Force = true
		if err := e.Restore(); err != nil {
			t.Error(err)
		}
		for _, c := range w.sent[n:] {
			if strings.HasPrefix(unguarded(c), "structure load "+showPrefix+"lift") {
				t.Errorf("loaded a box this run never saved: %q", c)
			}
		}
	})
	e := w.entrance()
	e.Lift = false
	_ = e.Play(nil)
	w.assertPutBack(t, before)
}

func TestALostReplyToTakingTheLock(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	w.drop = func(cmd string) bool { return strings.HasPrefix(cmd, "scoreboard objectives add "+showObjective) }
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	w.assertPutBack(t, before)
}

func TestALockNobodyOwnsDoesNotBlock(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	w.objectives[showObjective] = map[string]int{}
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	w.assertPutBack(t, before)
}

func TestAQueuedLoadIsNotARestore(t *testing.T) {
	w, _ := abandoned(t)
	w.queued = true
	e := w.entrance()
	e.Force = true
	if err := e.Restore(); err == nil {
		t.Fatal("a load still waiting for its chunks was taken as done")
	}
	if len(w.objectives) != 1 || len(w.structures) == 0 {
		t.Fatal("the saves and the lock must stay")
	}
}

func TestEverySaveMustBeConfirmed(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	w.drop = func(cmd string) bool {
		return strings.HasPrefix(unguarded(cmd), "structure save "+showPrefix+"l3 ")
	}
	err := w.entrance().Play(nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	if w.sentIndex("setblock") >= 0 || w.sentIndex("fill") >= 0 || !maps.Equal(before, w.snapshot()) {
		t.Fatal("changed blocks without every save")
	}
}

func TestPlayersInTheShaftAreMovedAtEveryStep(t *testing.T) {
	w := newWorld()
	e := w.entrance()
	e.Lights = false
	if err := e.Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{-46, -45, -44} {
		i := w.sentIndex("fill 439 " + strconv.Itoa(y) + " -1 441 " + strconv.Itoa(y) + " 1 ")
		if i < 1 || !strings.HasPrefix(w.sent[i-1], "tp @a[x=439,y=-46,z=-1,") {
			t.Errorf("layer %d is filled without moving players out first", y)
		}
	}
}

func TestTheCageHasARoof(t *testing.T) {
	w := newWorld()
	var open map[cellKey]string
	e := w.entrance()
	e.Lights = false
	if err := e.Play(func(*Point) { open = w.snapshot() }); err != nil {
		t.Fatal(err)
	}
	o := testOrigin
	for dx := -2; dx <= 2; dx++ {
		for dz := -2; dz <= 2; dz++ {
			if open[Point{X: o.X + dx, Y: o.Y + 4, Z: o.Z + dz}] != "iron_bars" {
				t.Fatalf("no roof at %d,%d", dx, dz)
			}
			edge := dx == -2 || dx == 2 || dz == -2 || dz == 2
			if edge && open[Point{X: o.X + dx, Y: o.Y + 3, Z: o.Z + dz}] != "iron_bars" {
				t.Fatalf("no wall below the roof at %d,%d", dx, dz)
			}
		}
	}
}

func TestAFailedReadWhileTakingTheLockReleasesIt(t *testing.T) {
	w := newWorld()
	failed := false
	w.fail = func(cmd string) error {
		if !failed && strings.HasPrefix(cmd, "scoreboard players test "+scoreOwner) {
			failed = true
			return errors.New("read server log: interrupted")
		}
		return nil
	}
	if err := w.entrance().Play(nil); err == nil {
		t.Fatal("want the read error")
	}
	if len(w.objectives) != 0 {
		t.Fatalf("the lock was left behind: %v", w.objectives)
	}
}

// The server writes a structure delete to disk at once but the blocks and the
// lock later, so a crash can bring back a half-done show after it finished.
func TestACrashThatForgetsTheRestoreCanStillBeUndone(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var mid *world
	duringShow(w, func() { w.save(); mid = w.disk; w.disk = nil })
	w.save()
	if err := w.entrance().Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	// Blocks and scores as they were mid-show, saves as they are now.
	mid.structures = w.structures
	w.disk = mid
	w.crash()
	e := w.entrance()
	e.Force = true
	if err := e.Restore(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, w.snapshot()) || len(w.objectives) != 0 {
		t.Fatal("the crash left the show's blocks with nothing to undo them")
	}
}
