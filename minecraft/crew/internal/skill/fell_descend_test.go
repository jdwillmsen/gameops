package skill

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// onPillar runs a fell until its unit is up a one-block pillar and in phase,
// and returns the pillar's block.
func onPillar(t *testing.T, phase fellPhase) (simWorld, *rig, *Fell, *capture, protocol.BlockPos) {
	t.Helper()
	w := oak(7)
	r := fellRig(t, w, 3)
	log := &capture{}
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 7, 0, nil, WithLogger(log)).(*Fell)
	stepUntil(t, r, f, func() bool { return f.phase == phase && len(f.pillar) > 0 })
	return w, r, f, log, f.pillar[len(f.pillar)-1]
}

func finishesClean(t *testing.T, w simWorld, r *rig, f *Fell) {
	t.Helper()
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.have("oak_log"); got != 7 {
		t.Errorf("oak_log = %d, want 7", got)
	}
	if got := w.count("grass_block") + w.count("mycelium"); got != 0 {
		t.Errorf("%d pillar blocks left behind", got)
	}
	onGround(t, r)
}

func TestFellBreaksAPillarBlockThatTurnedIntoAnother(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, into string
		phase      fellPhase
		ready      func(*Fell) bool
	}{
		{"before the break", "grass_block", fCut, func(*Fell) bool { return true }},
		{"during the break", "grass_block", fDescend, func(f *Fell) bool { return f.brk.open }},
		{"mycelium", "mycelium", fCut, func(*Fell) bool { return true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, r, f, _, top := onPillar(t, tc.phase)
			stepUntil(t, r, f, func() bool { return tc.ready(f) })
			w[top] = tc.into
			finishesClean(t, w, r, f)
		})
	}
}

func TestFellBreaksAPillarBlockThatComesBack(t *testing.T) {
	t.Parallel()
	w, r, f, _, top := onPillar(t, fDescend)
	gone := 0
	r.onTick = func() {
		// The second input after the break lands is the first the unit would
		// fall on: put the block back under it before then.
		if w[top] == "air" {
			if gone++; gone == 2 {
				w[top] = "dirt"
			}
		}
	}
	finishesClean(t, w, r, f)
	if got := w.count("dirt"); got != 18*18 {
		t.Errorf("%d pillar blocks left behind", got-18*18)
	}
}

// Water running into the broken cell holds nothing up, so there is nothing to
// break again.
func TestFellDropsThroughWaterThatRanIntoThePillarsCell(t *testing.T) {
	t.Parallel()
	w, r, f, _, top := onPillar(t, fDescend)
	before, gone := r.breaks, 0
	r.onTick = func() {
		if w[top] == "air" {
			if gone++; gone == 2 {
				w[top] = "water"
			}
		}
	}
	if st, err := r.run(f, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := r.breaks - before; got != 1 {
		t.Errorf("%d breaks on the way down, want only the pillar's block", got)
	}
}

// besideTrunk is a neighbour of the pillar on the side away from the tree.
func besideTrunk(top protocol.BlockPos) (protocol.BlockPos, mgl32.Vec3) {
	d := mgl32.Vec3{1, 0, 0}
	switch {
	case top.X() < treeX:
		d = mgl32.Vec3{-1, 0, 0}
	case top.X() == treeX && top.Z() < treeZ:
		d = mgl32.Vec3{0, 0, -1}
	case top.X() == treeX:
		d = mgl32.Vec3{0, 0, 1}
	}
	return protocol.BlockPos{top.X() + int32(d.X()), top.Y(), top.Z() + int32(d.Z())}, d
}

// whenBroken runs do once, as the unit is about to fall: two inputs after the
// block under it went.
func whenBroken(w simWorld, r *rig, top protocol.BlockPos, do func()) {
	gone := 0
	r.onTick = func() {
		if w[top] == "air" {
			if gone++; gone == 2 {
				do()
			}
		}
	}
}

// steers counts the pushes sent to a unit waiting to come down.
func steers(r *rig, f *Fell) *int {
	n := new(int)
	r.onWrite = func(pk packet.Packet) bool {
		if in, ok := pk.(*packet.PlayerAuthInput); ok && f.falling && in.MoveVector.Y() != 0 {
			*n++
		}
		return false
	}
	return n
}

// shift puts the unit on the ground, away from the middle of the pillar.
func shift(r *rig, top protocol.BlockPos, by mgl32.Vec3) {
	feet := feetAt(float32(top.X()), float32(top.Y()+1), float32(top.Z())).Add(by)
	r.send(&packet.CorrectPlayerMovePrediction{Position: feet.Add(mgl32.Vec3{0, 1.62, 0}), OnGround: true})
}

func staysUp(t *testing.T, r *rig, f *Fell) {
	t.Helper()
	if st, err := r.run(f, 1000); st != Failed || err == nil || err.Error() != "unit did not come down" {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestFellStepsOffANeighbourItCaughtOn(t *testing.T) {
	t.Parallel()
	// The box reaches past its cell from 0.2 off the middle.
	for _, by := range []float32{0.23, 0.35} {
		w, r, f, _, top := onPillar(t, fDescend)
		beside, d := besideTrunk(top)
		w[beside] = "stone"
		shift(r, top, d.Mul(by))
		finishesClean(t, w, r, f)
		if w[beside] != "stone" {
			t.Errorf("the block beside the pillar is %q, want it untouched", w[beside])
		}
	}
}

func TestFellDoesNotPushAUnitThatIsFalling(t *testing.T) {
	t.Parallel()
	w, r, f, _, top := onPillar(t, fDescend)
	_, d := besideTrunk(top)
	shift(r, top, d.Mul(0.35))
	pushed := steers(r, f)
	finishesClean(t, w, r, f)
	if *pushed != 0 {
		t.Errorf("%d pushes to a unit with nothing holding it", *pushed)
	}
}

func TestFellDoesNotWalkBackFromFarOffWhileWaitingToComeDown(t *testing.T) {
	t.Parallel()
	w, r, f, _, top := onPillar(t, fDescend)
	_, d := besideTrunk(top)
	far := d.Mul(3)
	// Moved only once it is waiting: a unit moved sooner is not on top when its
	// break ends, and waits for nothing.
	moved := false
	r.onTick = func() {
		if f.falling && !moved {
			moved = true
			w[protocol.BlockPos{top.X() + int32(far.X()), top.Y(), top.Z() + int32(far.Z())}] = "stone"
			shift(r, top, far)
		}
	}
	pushed := steers(r, f)
	staysUp(t, r, f)
	if *pushed != 0 {
		t.Errorf("%d pushes from three blocks away", *pushed)
	}
}

func TestFellDoesNotStepOverAHazardInThePillarsCell(t *testing.T) {
	t.Parallel()
	for _, hazard := range []string{"lava", "fire"} {
		t.Run(hazard, func(t *testing.T) {
			w, r, f, _, top := onPillar(t, fDescend)
			beside, d := besideTrunk(top)
			w[beside] = "stone"
			shift(r, top, d.Mul(0.35))
			whenBroken(w, r, top, func() { w[top] = hazard })
			pushed := steers(r, f)
			staysUp(t, r, f)
			if *pushed != 0 {
				t.Errorf("%d pushes towards the %s", *pushed, hazard)
			}
		})
	}
}

// What someone else put in the cell is theirs, and a unit held in the middle of
// it has nowhere to be pushed.
func TestFellLeavesABlockThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	for _, block := range []string{"chest", "oak_planks", "oak_log", "sand"} {
		t.Run(block, func(t *testing.T) {
			w, r, f, _, top := onPillar(t, fDescend)
			shift(r, top, mgl32.Vec3{0.1, 0, 0})
			before := r.breaks
			whenBroken(w, r, top, func() { w[top] = block })
			pushed := steers(r, f)
			st, err := r.run(f, 1000)
			if w[top] != block || r.breaks-before != 1 {
				t.Errorf("cell holds %q after %d breaks, want the %s left alone", w[top], r.breaks-before, block)
			}
			// A chest stands short of its cell, so the unit is down on it.
			if block != "chest" && (st != Failed || err == nil || err.Error() != "unit did not come down") {
				t.Errorf("status %v, err %v", st, err)
			}
			if *pushed != 0 {
				t.Errorf("%d pushes to a centred unit", *pushed)
			}
		})
	}
}

func TestFellLeavesGrassWhereItsPillarIsCobblestone(t *testing.T) {
	t.Parallel()
	w := oak(7)
	r := newRig(t, w, feetAt(3, 1, 3))
	r.give(0, idAxe, 1)
	r.give(1, idWoodenPick, 1)
	r.give(2, idCobblestone, 3)
	f := NewFell(w, r.self, "oak_log", "oak_log", "axe", 7, 0, nil).(*Fell)
	stepUntil(t, r, f, func() bool { return f.phase == fDescend && len(f.pillar) > 0 })
	top := f.pillar[len(f.pillar)-1]
	whenBroken(w, r, top, func() { w[top] = "grass_block" })
	staysUp(t, r, f)
	if w[top] != "grass_block" {
		t.Errorf("cell holds %q, want the grass left alone", w[top])
	}
}

// Each block of a pillar has its own tries, however many the one above took.
func TestFellTriesEachPillarBlockAfresh(t *testing.T) {
	t.Parallel()
	w := oak(8)
	r := fellRig(t, w, 2)
	f := newFell(w, r, 8).(*Fell)
	stepUntil(t, r, f, func() bool { return f.phase == fDescend && len(f.pillar) == 2 })
	cells := append([]protocol.BlockPos(nil), f.pillar...)
	gone, back := map[protocol.BlockPos]int{}, map[protocol.BlockPos]int{}
	r.onTick = func() {
		for _, c := range cells {
			if w[c] != "air" || back[c] == fallRebreaks {
				gone[c] = 0
			} else if gone[c]++; gone[c] == 2 {
				w[c] = "dirt"
				back[c]++
			}
		}
	}
	if st, err := r.run(f, 6000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	for _, c := range cells {
		if back[c] != fallRebreaks || w[c] != "air" {
			t.Errorf("a block came back %d times and is now %q", back[c], w[c])
		}
	}
}

// logged counts the lines logged under a name.
func logged(log *capture, name string) (n int) {
	for _, l := range log.lines {
		if l.event == name {
			n++
		}
	}
	return n
}

// A break that cannot finish ends in walking off, which says where the unit was
// stuck only if it had been waiting to come down.
func TestFellSaysWhereItStuckWhenABlockWillNotBreakAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		again bool
		want  int
	}{
		{"broken again", true, 1},
		{"first break", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, r, f, log, top := onPillar(t, fDescend)
			if tc.again {
				whenBroken(w, r, top, func() { w[top], r.stallBreaks = "dirt", true })
			} else {
				r.stallBreaks = true
			}
			for i := 0; i < 1000 && logged(log, "fell_pillar_left") == 0; i++ {
				if st, err := f.Step(t.Context(), r); st != Running {
					t.Fatalf("status %v, err %v", st, err)
				}
			}
			if logged(log, "fell_pillar_left") != 1 {
				t.Fatal("the unit never walked off")
			}
			if got := logged(log, "fell_stuck"); got != tc.want {
				t.Errorf("%d fell_stuck events, want %d", got, tc.want)
			}
		})
	}
}

func TestFellSaysWhereItStuck(t *testing.T) {
	t.Parallel()
	w, r, f, log, top := onPillar(t, fDescend)
	gone := 0
	r.onTick = func() {
		if w[top] != "air" {
			gone = 0
		} else if gone++; gone == 2 {
			w[top] = "dirt"
		}
	}
	st, err := r.run(f, 1000)
	if st != Failed || err == nil || err.Error() != "unit did not come down" {
		t.Fatalf("status %v, err %v", st, err)
	}
	var got map[string]any
	for _, l := range log.lines {
		if l.event == "fell_stuck" {
			got = l.fields
		}
	}
	if got == nil {
		t.Fatal("no fell_stuck event")
	}
	want := map[string]any{
		"feet_dx": 0.0, "feet_dy": 1.0, "feet_dz": 0.0, "on_ground": true,
		"top": "dirt", "below": "dirt", "height": 1, "waited": fallWait + 1, "rebreaks": fallRebreaks,
	}
	for k, v := range want {
		if n, ok := got[k].(float64); ok {
			if d := n - v.(float64); d > 0.45 || d < -0.45 {
				t.Errorf("%s = %v, want about %v", k, n, v)
			}
		} else if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("fields %v: no coordinates belong here", got)
	}
}
