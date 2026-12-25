package path

import (
	"errors"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestRouteRunInSlicesFindsTheSameWayAsOneSearch(t *testing.T) {
	w := openStated(40)
	from, to := protocol.BlockPos{2, 1, 2}, protocol.BlockPos{35, 1, 30}
	want, err := Find(w, from, to, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRoute(w, 2.5, 1, 2.5, to, 4096)
	steps := 0
	for {
		steps++
		plan, over, err := r.Step(8)
		if !over {
			if plan != nil || err != nil {
				t.Fatalf("unfinished search gave plan %v, err %v", plan, err)
			}
			continue
		}
		if err != nil || !slices.Equal(plan, want) {
			t.Fatalf("plan %v, err %v; want %v", plan, err, want)
		}
		break
	}
	if steps < 3 {
		t.Errorf("the search took %d steps of 8 nodes, want several", steps)
	}
}

func TestRouteStopsAtItsBudget(t *testing.T) {
	r := NewRoute(openStated(40), 2.5, 1, 2.5, protocol.BlockPos{35, 1, 35}, 20)
	for i := 0; i < 3; i++ {
		plan, over, err := r.Step(8)
		if over != (i == 2) {
			t.Fatalf("step %d: over %v", i, over)
		}
		if over && (plan != nil || !errors.Is(err, ErrNoPath)) {
			t.Fatalf("plan %v, err %v; want ErrNoPath", plan, err)
		}
	}
}
