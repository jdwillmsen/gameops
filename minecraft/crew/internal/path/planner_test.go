package path

import (
	"errors"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestPlannerRunInSlicesGivesWhatOneSearchDoes(t *testing.T) {
	open := openStated(60)
	penned := openStated(60)
	for x := int32(40); x <= 42; x++ {
		for z := int32(40); z <= 42; z++ {
			if x != 41 || z != 41 {
				penned[protocol.BlockPos{x, 1, z}] = block{"stone", nil}
				penned[protocol.BlockPos{x, 2, z}] = block{"stone", nil}
			}
		}
	}
	for name, c := range map[string]struct {
		world stated
		x, z  float32
		to    protocol.BlockPos
		fails bool
	}{
		"across open ground": {open, 2.5, 2.5, protocol.BlockPos{55, 1, 40}, false},
		"nowhere to go":      {penned, 2.5, 2.5, protocol.BlockPos{41, 1, 41}, true},
		"off centre":         {penned, 2.9, 2.9, protocol.BlockPos{41, 1, 41}, true},
	} {
		want, wantErr := FindFromPos(c.world, c.x, 1, c.z, c.to, 0)
		if c.fails != errors.Is(wantErr, ErrNoPath) {
			t.Fatalf("%s: err %v", name, wantErr)
		}
		p := NewPlanner(c.world, c.x, 1, c.z, c.to, 0)
		steps := 0
		for {
			steps++
			plan, over, err := p.Step(64)
			if !over {
				continue
			}
			if !slices.Equal(plan, want) || !errors.Is(err, wantErr) {
				t.Errorf("%s: plan %v, err %v; want %v, %v", name, plan, err, want, wantErr)
			}
			break
		}
		if steps < 2 {
			t.Errorf("%s: planned in %d step of 64 nodes, want several", name, steps)
		}
	}
}

// BenchmarkPlannerSlice is the most one tick spends of a search that fails,
// against BenchmarkFindExhaustsTheBudget for all of it.
func BenchmarkPlannerSlice(b *testing.B) {
	w := openStated(80)
	to := protocol.BlockPos{41, 1, 41}
	for x := int32(40); x <= 42; x++ {
		for z := int32(40); z <= 42; z++ {
			if x != 41 || z != 41 {
				w[protocol.BlockPos{x, 1, z}] = block{"stone", nil}
				w[protocol.BlockPos{x, 2, z}] = block{"stone", nil}
			}
		}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		p := NewPlanner(w, 2.5, 1, 2.5, to, 0)
		b.StartTimer()
		if _, over, _ := p.Step(512); over {
			b.Fatal("the search must outlast one slice")
		}
	}
}
