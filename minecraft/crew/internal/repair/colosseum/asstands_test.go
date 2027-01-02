package colosseum

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

// Taking the levers away must not change what the arena looks like: what was
// unlit stays unlit, what was lit stays lit, and the gates stay shut.
func TestTheArenaStandsAsBeforeWithoutItsLevers(t *testing.T) {
	ops, err := Plan()
	if err != nil {
		t.Fatal(err)
	}
	pal := repair.NewPalette()
	at := func(x, y, z int) string {
		g := repair.NewGrid(repair.Box{X0: x, Y0: y, Z0: z, X1: x, Y1: y, Z1: z})
		repair.Paint(g, pal, ops)
		return pal.Name(g.At(x, y, z))
	}
	// under the dust at the foot of the start gate and of a sally port
	for _, c := range [][3]int{{-306, 63, -819}, {-239, 63, -755}, {-239, 63, -762}} {
		if got := at(c[0], c[1], c[2]); got != "redstone_lamp" {
			t.Errorf("gate arc at %v is %q: the arc must stay unlit", c, got)
		}
	}
	// where the two operations-room levers were
	for _, c := range [][3]int{{-354, 51, -771}, {-355, 51, -767}} {
		if got := at(c[0], c[1], c[2]); got != "air" {
			t.Errorf("operations bank at %v is %q: the bank must stay unlit", c, got)
		}
	}
	if got := at(-295, 49, -758); got != "redstone_block" {
		t.Errorf("hall arm feed is %q: the arm was lit", got)
	}
	l, err := Layout()
	if err != nil {
		t.Fatal(err)
	}
	gates := 0
	for _, d := range l.Doors {
		if d.Group == "gates" {
			gates++
			if d.Default == "open" {
				t.Errorf("%s is built open", d.Name)
			}
		}
	}
	if gates != 3 {
		t.Errorf("%d gates", gates)
	}
}
