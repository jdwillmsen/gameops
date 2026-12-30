package arena

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// betweenWaves is the pit as the director runs it, between two waves.
func betweenWaves(w *world) *Entrance {
	e := w.entrance()
	e.Leftovers = true
	return e
}

// pitOpenAt runs the pit and calls seen with the world as it stood when the
// leftovers were dropped in.
func pitOpenAt(t *testing.T, w *world, seen func()) {
	t.Helper()
	done := false
	w.fail = func(cmd string) error {
		if !done && strings.HasPrefix(cmd, "tp @e[tag=arena_wave,") {
			done = true
			seen()
		}
		return nil
	}
	if err := betweenWaves(w).Pit(); err != nil {
		t.Fatal(err)
	}
	if !done {
		t.Fatal("nothing was dropped in")
	}
}

func TestPitPutsEveryBlockBack(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	pitOpenAt(t, w, func() {})
	w.assertPutBack(t, before)
}

func TestPitIsAFencedHoleWithALadderOut(t *testing.T) {
	w := newWorld()
	var open map[cellKey]string
	pitOpenAt(t, w, func() { open = w.snapshot() })
	o := testOrigin
	z := o.Z + 20
	for x := o.X - 1; x <= o.X+1; x++ {
		for dz := -1; dz <= 1; dz++ {
			for y := o.Y - 2; y <= o.Y; y++ {
				got := open[Point{X: x, Y: y, Z: z + dz}]
				if x == o.X-1 && dz == 0 {
					if got != "ladder" {
						t.Errorf("no ladder at y %d: %q", y, got)
					}
				} else if got != "" {
					t.Errorf("the hole is not open at %d %d %d: %q", x, y, z+dz, got)
				}
			}
			if got := open[Point{X: x, Y: o.Y - 3, Z: z + dz}]; got == "" {
				t.Errorf("no floor at the bottom at %d,%d", x, z+dz)
			}
		}
	}
	// Two high all round: more than anything can jump.
	for dx := -2; dx <= 2; dx++ {
		for dz := -2; dz <= 2; dz++ {
			if dx > -2 && dx < 2 && dz > -2 && dz < 2 {
				continue
			}
			want := "iron_bars"
			if dx == -2 && dz == 0 {
				want = "cut_sandstone"
			}
			for y := o.Y + 1; y <= o.Y+2; y++ {
				if got := open[Point{X: o.X + dx, Y: y, Z: z + dz}]; got != want {
					t.Errorf("edge %d,%d at y %d: %q, want %q", dx, dz, y, got, want)
				}
			}
		}
	}
	// The ladder runs up to the top of the post, which is the way out.
	for y := o.Y + 1; y <= o.Y+2; y++ {
		if got := open[Point{X: o.X - 1, Y: y, Z: z}]; got != "ladder" {
			t.Errorf("the ladder stops short of the post at y %d: %q", y, got)
		}
	}
}

func TestPitWarnsFirstAndStaysOpenBriefly(t *testing.T) {
	w := newWorld()
	var warned, opened, shut time.Time
	w.fail = func(cmd string) error {
		c := unguarded(cmd)
		switch {
		case warned.IsZero() && strings.Contains(c, "actionbar"):
			warned = w.clock
		case opened.IsZero() && strings.HasPrefix(c, "fill ") && strings.HasSuffix(c, " air"):
			opened = w.clock
		case shut.IsZero() && strings.HasPrefix(c, "structure load "+showPrefix+"pit"):
			shut = w.clock
		}
		return nil
	}
	if err := w.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	if d := opened.Sub(warned); warned.IsZero() || d < 3*time.Second || d > 6*time.Second {
		t.Errorf("opened %v after the warning", d)
	}
	if d := shut.Sub(opened); d < 4*time.Second || d > 12*time.Second {
		t.Errorf("open for %v", d)
	}
	for _, want := range []string{"playsound ", "particle "} {
		if i := w.sentIndex(want); i < 0 || i > w.sentIndex("fill ") {
			t.Errorf("no %sbefore it opens", want)
		}
	}
}

// A mob can climb the ladder out, so the leftovers are killed wherever they
// are by then: between waves every tagged mob is one.
func TestPitClearsEveryLeftoverAndNothingElse(t *testing.T) {
	w := newWorld()
	if err := betweenWaves(w).Pit(); err != nil {
		t.Fatal(err)
	}
	drop := w.sentIndex("tp @e[tag=arena_wave,type=!player] 440.5 -43 20.5")
	kill := w.sentIndex("kill @e[tag=arena_wave,type=!player]")
	shut := w.sentIndex("structure load " + showPrefix + "pit")
	if drop < 0 || kill < drop || shut < kill {
		t.Fatalf("drop %d, kill %d, shut %d", drop, kill, shut)
	}
	for _, c := range w.sent {
		if c := unguarded(c); strings.HasPrefix(c, "kill") && c != "kill @e[tag=arena_wave,type=!player]" {
			t.Errorf("kills something else: %q", c)
		}
	}
}

func TestPitLiftsPlayersOutWhileOpenAndBeforeItShuts(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	const out = "tp @a[x=439,y=-46,z=19,dx=2,dy=2,dz=2] 440 -43 15"
	lifts := 0
	open := w.sentIndex("fill 439 -46 19 441 -44 21 air")
	shut := w.sentIndex("structure load " + showPrefix + "pit")
	for _, c := range w.sent[open:shut] {
		if c == out {
			lifts++
		}
	}
	if lifts < 5 {
		t.Errorf("players lifted out %d times while it was open", lifts)
	}
	// In the same write as the floor going back, ahead of it.
	if i := w.sentIndex("structure load "); i < 3 || w.sent[i-1] != out {
		t.Errorf("not moved out just before it shuts: %v", w.sent[max(i-3, 0):i])
	}
}

func TestPitStaysShutOnSomething(t *testing.T) {
	w := newWorld()
	w.occupied = true
	before := w.snapshot()
	if err := w.entrance().Pit(); err == nil || !strings.Contains(err.Error(), "stayed shut") {
		t.Fatalf("err = %v", err)
	}
	if w.sentIndex("fill ") >= 0 {
		t.Fatal("opened under somebody")
	}
	w.assertPutBack(t, before)
}

func TestPitChecksTheArenaWhereItOpens(t *testing.T) {
	w := newWorld()
	delete(w.blocks, Point{X: testOrigin.X, Y: testOrigin.Y - 3, Z: testOrigin.Z + 20})
	before := w.snapshot()
	err := w.entrance().Pit()
	if err == nil || !strings.Contains(err.Error(), "arena") || w.sentIndex("structure save") >= 0 || !maps.Equal(before, w.snapshot()) {
		t.Fatalf("err = %v", err)
	}
}

func TestPitStoppedHalfwayPutsEverythingBack(t *testing.T) {
	full := newWorld()
	if err := full.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{1, 8, 20, 30, len(full.sent) / 2, len(full.sent) * 2 / 3, len(full.sent) * 3 / 4} {
		w := newWorld()
		before := w.snapshot()
		ctx, cancel := context.WithCancel(context.Background())
		w.fail = func(string) error {
			if len(w.sent) == at {
				cancel()
			}
			return nil
		}
		e := w.entrance()
		e.Context = ctx
		_ = e.Pit()
		w.assertPutBack(t, before)
		cancel()
	}
}

func TestPitSharesTheLock(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var pitErr, showErr error
	pitOpenAt(t, w, func() {
		showErr = w.entrance().Play(nil)
		pitErr = w.entrance().Pit()
	})
	if !errors.Is(showErr, ErrShowRunning) || !errors.Is(pitErr, ErrShowRunning) {
		t.Fatalf("show %v, pit %v", showErr, pitErr)
	}
	w.assertPutBack(t, before)
}

func TestRestoreShutsADeadDirectorsPit(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	dead := false
	w.fail = func(cmd string) error {
		if strings.HasPrefix(cmd, "tp @e[tag=arena_wave,") {
			dead = true
		}
		if dead {
			return errors.New("killed")
		}
		return nil
	}
	_ = betweenWaves(w).Pit()
	w.fail = nil
	if maps.Equal(before, w.snapshot()) {
		t.Fatal("the fixture did not leave the pit open")
	}
	n := len(w.sent)
	if err := forced(w).Restore(); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.sent[n:] {
		c = unguarded(c)
		if strings.HasPrefix(c, "structure load ") && !strings.HasPrefix(c, "structure load "+showPrefix+"pit ") {
			t.Errorf("loaded what the pit never saved: %q", c)
		}
	}
	w.assertPutBack(t, before)
}

// The pit must miss everything else that uses the floor.
func TestPitIsClearOfTheRest(t *testing.T) {
	o := testOrigin
	pit := Point{X: o.X, Y: o.Y, Z: o.Z + pitDistance}
	const half = liftReach
	if pitDistance <= 2*half+4 {
		t.Error("too near the lift and where players are moved off it")
	}
	for _, c := range LightCells(o) {
		if math.Abs(float64(c.X-pit.X)) <= half+2 && math.Abs(float64(c.Z-pit.Z)) <= half+2 {
			t.Errorf("light %v is by the pit", c)
		}
	}
	// The squad forms up north of the centre.
	for _, dx := range squadOffsets {
		p := squadStartPoint(arenaLayout(), 0)
		if math.Hypot(float64(p.X+dx-pit.X), float64(p.Z-pit.Z)) < 20 {
			t.Error("too near where the squad forms up, offset " + strconv.Itoa(dx))
		}
	}
}

// pitArena answers the entrance from the world and the fight from the sim.
func pitArena(w *world, s *sim) *FakeConsole {
	return &FakeConsole{Respond: func(cmd string) (string, error) {
		for _, p := range []string{"structure ", "scoreboard objectives add gameops", "scoreboard players test show_", "execute if score show_", "execute unless score show_", "execute if block", "execute unless block", "time ", "save ", "tickingarea add 3", "testfor @e[x="} {
			if strings.HasPrefix(cmd, p) || strings.Contains(cmd, "structure ") {
				return w.Exec(cmd)
			}
		}
		return s.Exec(cmd)
	}}
}

// pitRun fights a boss wave that leaves two adds behind, or a plain wave that
// leaves none, then a second wave. seen may rewrite a reply.
func pitRun(t *testing.T, mode PitMode, leftovers bool, seen func(cmd, reply string) string) (*FakeConsole, *world) {
	t.Helper()
	w, s, clock := newWorld(), newSim(), newFakeClock()
	first := wave("one", "zombie", 2, 1, 1)
	if leftovers {
		first = Wave{Name: "one", Boss: true, Mobs: []Mob{
			{Mob: "ravager", Count: 1, Tier: 1, Pen: 1}, {Mob: "zombie", Count: 2, Tier: 1, Pen: 1}}}
		s.bossRefill, s.countStep = 2, 0
	}
	f := pitArena(w, s)
	answer := f.Respond
	f.Respond = func(cmd string) (string, error) {
		// What was left is gone by the second wave.
		if leftovers && s.summons > 3 {
			s.countStep = 1
		}
		out, err := answer(cmd)
		if seen != nil {
			out = seen(cmd, out)
		}
		return out, err
	}
	d := newDirector(f, testBook(first, wave("two", "zombie", 1, 1, 2)), clock)
	d.Layout, d.Pit, d.OpenStartGate = arenaLayout(), mode, false
	res, err := d.Run()
	if err != nil || res.WavesCleared != 2 {
		t.Fatalf("mode %v: %+v, %v", mode, res, err)
	}
	if len(w.objectives) != 0 {
		t.Error("the lock was left")
	}
	return f, w
}

func pitsIn(f *FakeConsole) int { return f.Count("structure save " + showPrefix + "pit") }

func TestDirectorOpensThePitOnlyForLeftovers(t *testing.T) {
	for _, tc := range []struct {
		mode      PitMode
		leftovers bool
		pits      int
	}{
		{PitOff, true, 0}, {PitLeftovers, true, 1}, {PitLeftovers, false, 0}, {PitAlways, false, 1}, {PitAlways, true, 1},
	} {
		f, _ := pitRun(t, tc.mode, tc.leftovers, nil)
		if got := pitsIn(f); got != tc.pits {
			t.Errorf("mode %v leftovers %v: %d pits, want %d", tc.mode, tc.leftovers, got, tc.pits)
		}
	}
}

func TestTheDirectorsPitTakesTheLeftovers(t *testing.T) {
	f, w := pitRun(t, PitLeftovers, true, nil)
	// The move goes to the fight's console and the guarded kill to the world's.
	if f.Count("tp @e[tag="+waveTag) == 0 || w.kills == 0 {
		t.Fatal("the pit between waves left the mobs alone")
	}
}

// One "nothing there" may be another session's reply.
func TestAStrayMissDoesNotSkipThePit(t *testing.T) {
	bossDown, missed := false, false
	f, _ := pitRun(t, PitLeftovers, true, func(cmd, reply string) string {
		if cmd == bossCountCommand() && strings.Contains(reply, "No targets") {
			bossDown = true
		}
		if bossDown && !missed && cmd == countCommand() {
			missed = true
			return found(0)
		}
		return reply
	})
	if !missed || pitsIn(f) != 1 {
		t.Fatalf("missed %v, %d pits", missed, pitsIn(f))
	}
}

// Run by hand there are no leftovers, and a fight that starts meanwhile has
// its first wave under the same tag.
func TestPitByHandTouchesNoMobsOfAFight(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.sent {
		if strings.Contains(c, "tag="+waveTag) {
			t.Errorf("reaches the wave's mobs: %q", unguarded(c))
		}
	}
}

// takenOver gives the lock to another run when a command starting so is sent.
func takenOver(w *world, at string) {
	done := false
	w.fail = func(cmd string) error {
		if !done && strings.HasPrefix(unguarded(cmd), at) {
			done = true
			w.objectives[showObjective][scoreOwner] = 1
		}
		return nil
	}
}

func TestATakenOverPitKillsNothing(t *testing.T) {
	w := newWorld()
	takenOver(w, "tp @e[tag="+waveTag)
	if err := betweenWaves(w).Pit(); err == nil {
		t.Fatal("a pit taken over must not report success")
	}
	if w.kills != 0 {
		t.Fatalf("killed %d times without the lock", w.kills)
	}
}

func TestAPitTakenOverWhileOpeningDropsNothingIn(t *testing.T) {
	w := newWorld()
	takenOver(w, "fill 439 -46 19 441 -44 21 air")
	_ = betweenWaves(w).Pit()
	if w.sentIndex("tp @e[tag="+waveTag) >= 0 {
		t.Fatal("moved mobs over a hole that is no longer this run's")
	}
}

// writeWith is the one write that holds a command starting so.
func writeWith(t *testing.T, w *world, start string) []string {
	t.Helper()
	for _, b := range w.batches {
		lines := strings.Split(b, "\n")
		for i := range lines {
			lines[i] = unguarded(lines[i])
		}
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, start) }) {
			return lines
		}
	}
	t.Fatalf("nothing sent %q", start)
	return nil
}

func movedBefore(t *testing.T, lines []string, move, change string) {
	t.Helper()
	m := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, move) })
	c := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, change) })
	if m < 0 || c < 0 || m > c {
		t.Errorf("%q is not ahead of %q in one write: %v", move, change, lines)
	}
}

func TestPitMovesPlayersInTheWriteThatOpensIt(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	movedBefore(t, writeWith(t, w, "fill 439 -46 19 441 -44 21 air"), "tp @a[x=438,y=-46,z=18,", "fill ")
}

func TestPitMovesMobsUpInTheWriteThatShutsIt(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Pit(); err != nil {
		t.Fatal(err)
	}
	load := "structure load " + showPrefix + "pit "
	movedBefore(t, writeWith(t, w, load), "tp @e[type=!player,x=439,y=-46,z=19,", load)
}

// A later build may record a part this one cannot put back. Releasing its
// lock would leave those blocks changed with nothing saying so.
func TestRestoreRefusesPartsItDoesNotKnow(t *testing.T) {
	for _, parts := range []int{8, partLights | 8, -1} {
		w, _ := abandoned(t)
		w.objectives[showObjective][scoreParts] = parts
		owner := w.objectives[showObjective][scoreOwner]
		half := w.snapshot()
		e := forced(w)
		if err := e.Restore(); err == nil || !strings.Contains(err.Error(), "newer build") {
			t.Fatalf("parts %d: %v", parts, err)
		}
		if !maps.Equal(half, w.snapshot()) || len(w.objectives) != 1 || w.objectives[showObjective][scoreOwner] != owner {
			t.Fatalf("parts %d: the lock and the blocks must be left as they were", parts)
		}
	}
}
