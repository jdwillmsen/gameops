package path

import (
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// shy keeps off rails, for good or while there is another way.
type shy struct {
	world
	never bool
}

func (s shy) NoRails() bool { return s.never }

func TestAPlanStepsOntoAFenceTopOnlyAsToldTo(t *testing.T) {
	from, to := protocol.BlockPos{5, 2, 5}, protocol.BlockPos{9, 2, 5}
	top := protocol.BlockPos{7, 2, 5}
	// Two platforms with a fence between them, over a drop too deep to cross.
	w := open(16)
	w.box("air", 0, 0, 0, 15, 0, 15)
	w.box("stone", 4, 1, 4, 6, 1, 6)
	w.box("oak_fence", 7, 1, 5, 7, 1, 5)
	w.box("stone", 8, 1, 4, 10, 1, 6)
	over := func(plan []protocol.BlockPos) bool {
		for _, c := range plan {
			if c == top {
				return true
			}
		}
		return false
	}
	if plan, err := Find(w, from, to, 0); err != nil {
		t.Fatalf("no rule: plan %v, err %v", plan, err)
	}
	if plan, err := Find(shy{w, false}, from, top, 0); err != nil || !over(plan) {
		t.Errorf("as a last way: plan %v, err %v, want it over the fence", plan, err)
	}
	if plan, err := Find(shy{w, true}, from, top, 0); !errors.Is(err, ErrNoPath) {
		t.Errorf("never: plan %v, err %v, want no way", plan, err)
	}
	if plan, err := Find(shy{w, true}, top, to, 0); err != nil {
		t.Errorf("off a fence the unit is on: %v, %v", plan, err)
	}
	// With a bridge beside it the fence is left alone.
	w.box("stone", 4, 1, 7, 10, 1, 7)
	if plan, err := Find(shy{w, false}, from, to, 0); err != nil || over(plan) {
		t.Errorf("with a bridge: plan %v, err %v, want it round the fence", plan, err)
	}
}

// beside is a world in which the unit may not jump, as along a raised bed.
type beside struct{ world }

func (beside) NoJump(_, _ protocol.BlockPos) bool { return true }

// trap is a platform with a hole beside it that holds the unit.
func trap() world {
	w := open(16)
	w.box("stone", 0, 1, 0, 15, 1, 15)
	w.box("air", 7, 1, 5, 7, 1, 5)
	return w
}

func TestADropIntoAHoleStrandsUnlessABlockBesideItIsUnknown(t *testing.T) {
	from, hole := protocol.BlockPos{6, 2, 5}, protocol.BlockPos{7, 1, 5}
	w := trap()
	if plan, err := Find(beside{w}, from, hole, 0); !errors.Is(err, ErrNoPath) {
		t.Errorf("plan %v, err %v, want no way into the hole", plan, err)
	}
	if _, err := Find(w, from, hole, 0); err != nil {
		t.Errorf("with jumps: %v", err)
	}
	delete(w, protocol.BlockPos{8, 1, 5})
	if _, err := Find(beside{w}, from, hole, 0); err != nil {
		t.Errorf("with a side not loaded: %v, want it taken for a way out", err)
	}
}

// pits are weighed on a budget of their own, or a plan with many drops would
// refuse leaps that it can take.
func TestWeighingADropLeavesThePlansLeapsTheirBudget(t *testing.T) {
	// A walled ledge with a gap in it, which the way along leaps.
	w := open(24)
	w.box("stone", 0, 1, 0, 23, 5, 23)
	w.box("air", 10, 3, 10, 14, 5, 10)
	w.box("air", 12, 1, 10, 12, 2, 10)
	v := newView(w)
	v.searched = 7
	if v.pit(protocol.BlockPos{10, 3, 10}, 3) == nil {
		t.Fatal("the hole is not a pit")
	}
	if v.searched != 7 || v.pitSearched == 0 {
		t.Errorf("the plan's count went from 7 to %d and the drop's to %d", v.searched, v.pitSearched)
	}
}

// On open ground the detours round a closed fence take every node there is long
// before the way over it is tried.
func TestAPlanFromAfarStillGoesOverAFenceThatHasNoWayRound(t *testing.T) {
	w := open(96)
	w.box("oak_fence", 45, 1, 45, 51, 1, 51)
	w.box("air", 46, 1, 46, 50, 1, 50)
	w.box("stone", 44, 1, 48, 44, 1, 48)
	to := protocol.BlockPos{48, 1, 48}
	for _, from := range []protocol.BlockPos{{40, 1, 48}, {28, 1, 48}, {8, 1, 48}} {
		if plan, err := Find(shy{w, false}, from, to, 0); err != nil {
			t.Errorf("from %v: plan %v, err %v", from, plan, err)
		}
		if plan, err := Find(shy{w, true}, from, to, 0); !errors.Is(err, ErrNoPath) {
			t.Errorf("never, from %v: plan %v, err %v, want no way", from, plan, err)
		}
	}
}

// A miss has to have a way back that the unit may take.
func TestALeapCountsNoWayBackOverAFenceThatIsNeverTaken(t *testing.T) {
	from, to, fell := protocol.BlockPos{5, 4, 9}, protocol.BlockPos{5, 4, 11}, protocol.BlockPos{5, 1, 10}
	w := trench()
	w.box("stone", 8, 1, 10, 10, 1, 10)
	w.box("oak_slab", 9, 2, 10, 9, 2, 10)
	w.box("oak_fence", 10, 2, 10, 10, 2, 10)
	for _, c := range [][2]protocol.BlockPos{{from, to}, {fell, from}} {
		if plan, err := Find(shy{w, false}, c[0], c[1], 0); err != nil {
			t.Errorf("as a last way, %v to %v: plan %v, err %v", c[0], c[1], plan, err)
		}
		if plan, err := Find(shy{w, true}, c[0], c[1], 0); !errors.Is(err, ErrNoPath) {
			t.Errorf("never, %v to %v: plan %v, err %v, want no way", c[0], c[1], plan, err)
		}
	}
}
