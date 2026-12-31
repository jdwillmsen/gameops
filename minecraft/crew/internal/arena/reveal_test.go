package arena

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// reveal runs the lift for a ravager and notes when each command was sent.
type reveal struct {
	w     *world
	at    []time.Time
	cmds  []string
	stood map[cellKey]string
}

func runReveal(t *testing.T, lights bool) *reveal {
	t.Helper()
	r := &reveal{w: newWorld()}
	r.w.fail = func(cmd string) error {
		c := unguarded(cmd)
		r.cmds, r.at = append(r.cmds, c), append(r.at, r.w.clock)
		if r.stood == nil && strings.HasPrefix(c, "title ") && strings.Contains(c, " title ") {
			r.stood = r.w.snapshot()
		}
		return nil
	}
	e := r.w.entrance()
	e.Lights, e.Name = lights, "The Warlord"
	if err := e.Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	return r
}

// find is the first command from i on that holds every part, or -1.
func (r *reveal) find(i int, parts ...string) int {
next:
	for ; i < len(r.cmds); i++ {
		for _, p := range parts {
			if !strings.Contains(r.cmds[i], p) {
				continue next
			}
		}
		return i
	}
	return -1
}

func TestDarknessEndsBeforeTheFloorOpens(t *testing.T) {
	r := runReveal(t, true)
	off, open := r.find(0, "darkness 0"), r.find(0, "fill 439 -46 -1 441 -44 1 air")
	if off < 0 || open < off {
		t.Fatalf("darkness off at %d, floor open at %d", off, open)
	}
	if d := r.at[open].Sub(r.at[off]); d < 1500*time.Millisecond {
		t.Errorf("only %v for the darkness to fade", d)
	}
}

func TestTheShaftIsWalledWithNothingToSee(t *testing.T) {
	r := runReveal(t, false)
	if r.stood == nil {
		t.Fatal("the boss was never announced")
	}
	o := testOrigin
	for dx := -2; dx <= 2; dx++ {
		for dz := -2; dz <= 2; dz++ {
			edge := dx == -2 || dx == 2 || dz == -2 || dz == 2
			for dy := 1; dy <= 6; dy++ {
				got := r.stood[Point{X: o.X + dx, Y: o.Y + dy, Z: o.Z + dz}]
				if (edge || dy == 6) && got != "barrier" {
					t.Fatalf("%d,%d,%d is %q, not a barrier", dx, dy, dz, got)
				}
			}
		}
	}
	if r.find(0, "iron_bars") >= 0 {
		t.Error("bars are still put round it")
	}
}

func TestThePlatformClimbsALayerASecondToTwoAboveTheFloor(t *testing.T) {
	r := runReveal(t, false)
	var last time.Time
	for _, y := range []int{-46, -45, -44, -43, -42} {
		i := r.find(0, "fill 439 "+strconv.Itoa(y)+" -1 441 "+strconv.Itoa(y)+" 1 ")
		if i < 0 {
			t.Fatalf("no layer at %d", y)
		}
		if !last.IsZero() && r.at[i].Sub(last) < time.Second {
			t.Errorf("layer %d only %v after the one below", y, r.at[i].Sub(last))
		}
		last = r.at[i]
		for _, want := range []string{"playsound tile.piston.out", "particle "} {
			if j := r.find(i, want); j < 0 || r.at[j].Sub(r.at[i]) > 500*time.Millisecond {
				t.Errorf("layer %d rises without %q", y, want)
			}
		}
	}
}

func TestTheBossStandsUpThereAndIsAnnounced(t *testing.T) {
	r := runReveal(t, false)
	title := r.find(0, "title ", " title The Warlord")
	sink := r.find(0, "fill 439 -42 -1 441 -42 1 air")
	if title < 0 || sink < title {
		t.Fatalf("title at %d, sinking at %d", title, sink)
	}
	if d := r.at[sink].Sub(r.at[title]); d < 4*time.Second {
		t.Errorf("stood there for %v", d)
	}
	if r.find(0, "playsound mob.enderdragon.growl") < 0 {
		t.Error("no sound of its own")
	}
	lit := 0
	for p, b := range r.stood {
		if b == "light_block_15" && p.Y > testOrigin.Y && p.Y <= testOrigin.Y+6 {
			lit++
		}
	}
	if lit < 4 {
		t.Errorf("%d light blocks", lit)
	}
	weak, strong := r.find(0, "effect @e[", "weakness", " 255 "), r.find(0, "effect @e[", "weakness 0")
	if weak < 0 || weak > title || strong < sink {
		t.Errorf("weakness on at %d and off at %d, around %d to %d", weak, strong, title, sink)
	}
	up := r.find(0, "tp @e[type=!player", "440.5 -41 0.5")
	down := r.find(sink, "tp @e[type=!player", "440.5 -43 0.5")
	if up < 0 || down < 0 {
		t.Errorf("stood at %d, set down at %d", up, down)
	}
}

// A dark boss on a dark platform was a smudge from across the floor.
func TestTheBossStandsOnAGlowingTopOverRed(t *testing.T) {
	r := runReveal(t, false)
	o := testOrigin
	for dy, want := range map[int]string{1: "red_concrete", 2: "sea_lantern"} {
		if got := r.stood[Point{X: o.X, Y: o.Y + dy, Z: o.Z}]; got != want {
			t.Errorf("layer %d is %q, want %q", dy, got, want)
		}
	}
}
