package skill

import (
	"context"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// openedAt takes a column out of a wall on the given tick, as another unit or
// a player might.
type openedAt struct {
	*Build
	w          simWorld
	tick, open int
}

func (s *openedAt) Step(ctx context.Context, a Actuator) (Status, error) {
	if s.tick++; s.tick == s.open {
		s.w.fill("air", 13, 1, 20, 13, 3, 20)
	}
	return s.Build.Step(ctx, a)
}

// A cell walled off while its walk is searched, and opened before the build
// has given up on it, is built: a remembered dead walk is not a last word.
func TestBuildLooksAgainBeforeGivingACellUpFromMemory(t *testing.T) {
	t.Parallel()
	for _, open := range []int{1, 4, 8, 12} {
		w := flatWorld(60)
		w.fill("stone", 13, 1, 13, 27, 3, 27)
		w.fill("air", 14, 1, 14, 26, 3, 26)
		r := creativeRig(t, w, 2, 1, 20)
		r.goCreative()
		cell := protocol.BlockPos{20, 1, 20}
		b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: cell, Block: "oak_planks"}}})
		if st, err := r.run(&openedAt{Build: b, w: w, open: open}, 4000); st != Done || err != nil || w[cell] != "oak_planks" {
			t.Errorf("opened at tick %d: status %v, err %v", open, st, err)
		}
	}
}
