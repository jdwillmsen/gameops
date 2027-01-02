package arena

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The top of the outer wall, the farthest anyone can stand, measured from the
// generator's plan.
const farthestInArena = 119.8

func TestTheShowReachesTheWholeArena(t *testing.T) {
	r := runReveal(t, true)
	radius := regexp.MustCompile(`@a\[x=-?\d+,y=-?\d+,z=-?\d+,r=(\d+)\]`)
	for _, c := range r.cmds {
		if m := radius.FindStringSubmatch(c); m != nil {
			if n, _ := strconv.Atoi(m[1]); float64(n) <= farthestInArena || n > 125 {
				t.Errorf("reaches %d blocks: %q", n, c)
			}
		}
		// Without a minimum volume a sound stops about 16 blocks a step of
		// volume from where it is played.
		if strings.HasPrefix(c, "playsound ") {
			f := strings.Fields(c)
			if len(f) != 9 && !(len(f) == 7 && strings.HasPrefix(f[2], "@a[")) {
				t.Errorf("no minimum volume: %q", c)
			}
		}
	}
}

func TestAColumnOfLightStandsOverTheBoss(t *testing.T) {
	r := runReveal(t, false)
	o := testOrigin
	for dy := cageRoof + 2; dy <= markerTop; dy++ {
		if got := r.stood[Point{X: o.X, Y: o.Y + dy, Z: o.Z}]; got != "end_rod" {
			t.Fatalf("no light at %d above the floor: %q", dy, got)
		}
	}
	if off, sink := r.find(0, "fill 440 -36 0 ", " air"), r.find(0, "fill 439 -42 -1 441 -42 1 air"); off < 0 || off > sink {
		t.Errorf("the light goes at %d, the boss sinks at %d", off, sink)
	}
}

func TestNothingIsChangedUnderAnythingOverhead(t *testing.T) {
	w := newWorld()
	w.blocks[Point{X: testOrigin.X, Y: testOrigin.Y + markerTop, Z: testOrigin.Z}] = "stone"
	before := w.snapshot()
	e := w.entrance()
	e.Lights = false
	err := e.Play(nil)
	if err == nil || !strings.Contains(err.Error(), "arena") || w.sentIndex("structure save") >= 0 || len(w.snapshot()) != len(before) {
		t.Fatalf("err = %v", err)
	}
}
