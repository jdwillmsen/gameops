package path

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// open is air over a floor whose surface is at y 1.
func open(size int32) world {
	w := flat(size)
	for x := int32(0); x < size; x++ {
		for y := int32(1); y <= 10; y++ {
			for z := int32(0); z < size; z++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	return w
}

func (w world) box(name string, x0, y0, z0, x1, y1, z1 int32) {
	for x := x0; x <= x1; x++ {
		for y := y0; y <= y1; y++ {
			for z := z0; z <= z1; z++ {
				w[protocol.BlockPos{x, y, z}] = name
			}
		}
	}
}

// stepCourse is the drops course's jump steps: six columns, each a block higher
// than the last and a gap from it.
func stepCourse() world {
	w := open(24)
	for k := int32(0); k < 6; k++ {
		w.box("stone", 3+3*k, 1, 10, 4+3*k, 1+k, 12)
	}
	return w
}

// trench is two ledges three high the width of the world, a gap apart.
func trench() world {
	w := open(24)
	w.box("stone", 0, 1, 0, 23, 3, 9)
	w.box("stone", 0, 1, 11, 23, 3, 23)
	return w
}

func TestLeapsUpTheStepCourseStopAtTheFallLimit(t *testing.T) {
	w := stepCourse()
	for k := int32(0); k < 6; k++ {
		plan, err := Find(w, protocol.BlockPos{1, 1, 11}, protocol.BlockPos{3 + 3*k, 2 + k, 11}, 0)
		if want := k < 4; (err == nil) != want {
			t.Errorf("drops-step-%d: plan %v, err %v", k+1, plan, err)
		}
	}
}

func TestALeapOverATrenchNeedsAWayBackOut(t *testing.T) {
	from, to := protocol.BlockPos{5, 4, 9}, protocol.BlockPos{5, 4, 11}
	if plan, err := Find(trench(), from, to, 0); err == nil {
		t.Errorf("closed trench: planned %v", plan)
	}
	w := trench()
	// Steps in the trench, up to the near ledge.
	for i := int32(0); i < 3; i++ {
		w.box("stone", 8+i, 1, 10, 8+i, 1+i, 10)
	}
	if plan, err := Find(w, from, to, 0); err != nil || len(plan) != 1 {
		t.Errorf("with a staircase: plan %v, err %v", plan, err)
	}
}

// Two floors whose only way out is a jump that drops a miss onto the other
// must not make each other safe.
func TestFloorsThatOnlyVouchForEachOtherAreNoWayOut(t *testing.T) {
	var (
		from, to = protocol.BlockPos{0, 4, 0}, protocol.BlockPos{2, 4, 0}
		a, b     = protocol.BlockPos{0, 1, 5}, protocol.BlockPos{2, 1, 5}
	)
	jumpOut := func(missOnto protocol.BlockPos) *wayCell {
		return &wayCell{leaps: []leap{{move: move{pos: from}, misses: []protocol.BlockPos{missOnto}}}}
	}
	cells := map[protocol.BlockPos]*wayCell{a: jumpOut(b), b: jumpOut(a)}
	if leadBack(cells, []protocol.BlockPos{a}, from, to) {
		t.Error("two floors vouched for each other")
	}
	// A miss that comes back to where the jump was taken is only a retry.
	cells = map[protocol.BlockPos]*wayCell{a: jumpOut(a)}
	if !leadBack(cells, []protocol.BlockPos{a}, from, to) {
		t.Error("a retry counted as a trap")
	}
}

// An open field is far wider than the search for a way back, which still has
// to find the steps beside the first column.
func TestAWayBackIsFoundAcrossAnOpenField(t *testing.T) {
	w := open(128)
	for i := int32(0); i < 4; i++ {
		w.box("stone", 60, 1, 60+3*i, 61, 3, 61+3*i)
	}
	w.box("stone", 62, 1, 60, 62, 2, 61)
	w.box("stone", 63, 1, 60, 63, 1, 61)
	if _, err := Find(w, protocol.BlockPos{60, 4, 60}, protocol.BlockPos{60, 4, 70}, 0); err != nil {
		t.Errorf("no way up the level course: %v", err)
	}
}

// A deck of slits offers a leap at every step, each with a long way back.
func TestOnePlanSharesOneSearchForWaysBack(t *testing.T) {
	w := open(48)
	for z := int32(0); z < 48; z++ {
		if z%3 != 2 {
			w.box("stone", 0, 3, z, 47, 3, z)
		}
	}
	v := newView(w)
	from := protocol.BlockPos{24, 4, 3}
	find(v, from, centre(from.X()), 4, centre(from.Z()), protocol.BlockPos{24, 4, 45}, 400)
	if v.searched == 0 || v.searched > wayBudget {
		t.Errorf("looked through %d cells, want 1 to %d", v.searched, wayBudget)
	}
}

// A knock can drop the unit beside the gap as well as into it.
func TestNoLeapBesideWhereAKnockWouldHurt(t *testing.T) {
	from, to := protocol.BlockPos{10, 4, 9}, protocol.BlockPos{10, 4, 11}
	for name, spoil := range map[string]func(world){
		"lava":        func(w world) { w.box("lava", 9, 1, 10, 9, 1, 10) },
		"a deep hole": func(w world) { w.box("air", 9, 0, 10, 9, 0, 10) },
	} {
		w := trench()
		w.box("stone", 16, 1, 10, 16, 1, 10)
		w.box("stone", 17, 1, 10, 17, 2, 10)
		if plan, err := Find(w, from, to, 0); err != nil || len(plan) != 1 {
			t.Fatalf("open trench beside: plan %v, err %v", plan, err)
		}
		spoil(w)
		if plan, err := Find(w, from, to, 0); err == nil && len(plan) == 1 {
			t.Errorf("%s beside the gap: planned %v", name, plan)
		}
	}
}

// What the budget cut off is not remembered as having no way back.
func TestASearchOutOfBudgetRemembersNothing(t *testing.T) {
	w := trench()
	w.box("stone", 16, 1, 10, 16, 1, 10)
	w.box("stone", 17, 1, 10, 17, 2, 10)
	v := newView(w)
	from := protocol.BlockPos{10, 4, 9}
	at := &node{pos: from, y: 4, x: centre(from.X()), z: centre(from.Z())}
	v.searched = wayBudget - 1
	if got := leaps(v, at); len(got) != 0 || len(v.ways) != 0 {
		t.Errorf("one cell of budget left: leaps %v, remembered %v", got, v.ways)
	}
	v.searched = 0
	if len(leaps(v, at)) != 1 {
		t.Error("no leap with the budget restored")
	}
}

func BenchmarkStepCourse(b *testing.B) {
	w := stepCourse()
	for k := int32(0); k < 6; k++ {
		b.Run(string(rune('1'+k)), func(b *testing.B) {
			for b.Loop() {
				_, _ = Find(w, protocol.BlockPos{1, 1, 11}, protocol.BlockPos{3 + 3*k, 2 + k, 11}, 0)
			}
		})
	}
}

// A hole over a wide closed floor is weighed from every side of it. That must
// not leave nothing for the one crossing that is on the way.
func TestOneBadHoleDoesNotSpendTheWholeWayBackBudget(t *testing.T) {
	w := open(40)
	// A deck three over the floor, with a hole near the start and a trench
	// across the route.
	w.box("stone", 0, 3, 0, 39, 3, 39)
	w.box("air", 10, 3, 10, 10, 3, 10)
	w.box("air", 0, 3, 32, 39, 3, 32)
	// A wall under the deck shuts the floor below the hole off from the trench,
	// which has steps back up.
	w.box("stone", 0, 1, 28, 39, 2, 28)
	w.box("stone", 8, 1, 32, 8, 1, 32)
	w.box("stone", 9, 1, 32, 9, 2, 32)
	// The far side is a block higher, so only a jump from the near one gets
	// onto it.
	w.box("stone", 0, 4, 33, 39, 4, 39)
	from, to := protocol.BlockPos{10, 4, 5}, protocol.BlockPos{10, 5, 36}
	if plan, err := Find(w, from, to, 0); err != nil {
		t.Errorf("no crossing: plan %v, err %v", plan, err)
	}
}
