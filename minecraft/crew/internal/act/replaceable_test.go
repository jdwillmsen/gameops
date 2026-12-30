package act

import "testing"

// The server puts no block into a flower or a sapling, though both are walked
// through.
func TestPlantsAreNotBuiltOver(t *testing.T) {
	t.Parallel()
	for _, n := range []string{"poppy", "open_eyeblossom", "oak_sapling"} {
		if replaceable(n) {
			t.Errorf("%s reads as replaceable", n)
		}
	}
	for _, n := range []string{"air", "short_grass", "water"} {
		if !replaceable(n) {
			t.Errorf("%s reads as occupied", n)
		}
	}
}
