package arena

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testOrigin = Point{X: 440, Y: -44, Z: 0}

type cellKey = Point

func (p Point) String() string { return fmt.Sprintf("%d,%d,%d", p.X, p.Y, p.Z) }

// world answers the entrance's commands the way a private Bedrock server was
// seen to answer them, over a map of blocks.
type world struct {
	blocks     map[cellKey]string
	structures map[string]map[cellKey]string
	objectives map[string]map[string]int
	areas      map[string]bool
	gametime   int
	sent       []string
	// fail, when set, can turn a command away, as a restarting server does.
	fail func(cmd string) error
	// occupied says an entity is in the lift's volume.
	occupied bool
	// linger is how many more checks still see a player who was moved off.
	linger int
	clock  time.Time
	// drop, when set, loses the reply to a command the server still runs.
	drop func(cmd string) bool
	// queued answers a load as the server does for unloaded chunks.
	queued bool
	// disk is what a crash would leave: the world at the last finished save.
	disk *world
}

// save keeps what a server that crashes now would come back with.
func (w *world) save() {
	d := &world{blocks: maps.Clone(w.blocks), structures: maps.Clone(w.structures),
		objectives: map[string]map[string]int{}, areas: maps.Clone(w.areas), gametime: w.gametime}
	for name, scores := range w.objectives {
		d.objectives[name] = maps.Clone(scores)
	}
	w.disk = d
}

// crash loses everything the last save does not hold.
func (w *world) crash() {
	d := w.disk
	w.blocks, w.structures, w.objectives, w.areas, w.gametime = d.blocks, d.structures, d.objectives, d.areas, d.gametime
}

func newWorld() *world {
	w := &world{
		blocks:     map[cellKey]string{},
		structures: map[string]map[cellKey]string{},
		objectives: map[string]map[string]int{},
		areas:      map[string]bool{},
		gametime:   10000,
	}
	o := testOrigin
	for x := o.X - 60; x <= o.X+60; x++ {
		for z := o.Z - 60; z <= o.Z+60; z++ {
			w.blocks[cellKey{X: x, Y: o.Y, Z: z}] = fmt.Sprintf("floor%d", (x+z)&3)
		}
	}
	for x := o.X - 2; x <= o.X+2; x++ {
		for z := o.Z - 2; z <= o.Z+2; z++ {
			for y := o.Y - 3; y < o.Y; y++ {
				w.blocks[cellKey{X: x, Y: y, Z: z}] = "under"
			}
		}
	}
	return w
}

func (w *world) get(p cellKey) string {
	if b, ok := w.blocks[p]; ok {
		return b
	}
	return "air"
}

func (w *world) snapshot() map[cellKey]string {
	m := map[cellKey]string{}
	for k, v := range w.blocks {
		if v != "air" {
			m[k] = v
		}
	}
	return m
}

// Exec costs what a send, the server's one line a tick and a read of the log
// were measured to cost.
func (w *world) Exec(batch string) (string, error) {
	w.clock = w.clock.Add(150*time.Millisecond + time.Duration(strings.Count(batch, "\n")+3)*50*time.Millisecond)
	var out []string
	for _, cmd := range strings.Split(batch, "\n") {
		if w.fail != nil {
			if err := w.fail(cmd); err != nil {
				return "", err
			}
		}
		w.sent = append(w.sent, cmd)
		w.gametime++
		if r := w.run(strings.Fields(cmd)); r != "" && (w.drop == nil || !w.drop(cmd)) {
			out = append(out, r)
		}
	}
	return strings.Join(out, "\n"), nil
}

func ints(s []string) []int {
	n := make([]int, len(s))
	for i, v := range s {
		n[i], _ = strconv.Atoi(v)
	}
	return n
}

func (w *world) box(c []int, f func(cellKey)) {
	for x := min(c[0], c[3]); x <= max(c[0], c[3]); x++ {
		for y := min(c[1], c[4]); y <= max(c[1], c[4]); y++ {
			for z := min(c[2], c[5]); z <= max(c[2], c[5]); z++ {
				f(cellKey{X: x, Y: y, Z: z})
			}
		}
	}
}

// selectorPattern is a selector the server parses: no empty argument.
var selectorPattern = regexp.MustCompile(`@[aers](\[[^\[\],]+(,[^\[\],]+)*\])?( |$)`)

func (w *world) run(f []string) string {
	if line := strings.Join(f, " "); strings.Count(line, "@") != len(selectorPattern.FindAllString(line, -1)) {
		return "Syntax error: Unexpected selector"
	}
	switch f[0] {
	case "execute":
		return w.execute(f)
	case "save":
		switch f[1] {
		case "hold":
			return "Saving..."
		case "query":
			w.save()
			return "Data saved. Files are now ready to be copied."
		}
		return "Changes to the world are resumed."
	case "fill":
		w.box(ints(f[1:7]), func(p cellKey) { w.blocks[p] = f[7] })
		return "filled"
	case "setblock":
		c := ints(f[1:4])
		w.blocks[cellKey{X: c[0], Y: c[1], Z: c[2]}] = strings.Join(f[4:], " ")
		return "Block placed"
	case "testforblock":
		c := ints(f[1:4])
		at := cellKey{X: c[0], Y: c[1], Z: c[2]}
		if want := strings.Join(f[4:], " "); w.get(at) != want {
			return "The block at " + at.String() + " is " + w.get(at) + " (expected: " + want + ")."
		}
		return "Successfully found the block at " + at.String() + "."
	case "structure":
		name := f[2]
		switch f[1] {
		case "save":
			c := ints(f[3:9])
			s := map[cellKey]string{}
			w.box(c, func(p cellKey) { s[cellKey{X: p.X - c[0], Y: p.Y - c[1], Z: p.Z - c[2]}] = w.get(p) })
			w.structures[name] = s
			if w.disk != nil {
				w.disk.structures[name] = s
			}
			return "Saved a structure with name " + name
		case "load":
			s, ok := w.structures[name]
			if !ok {
				return "The structure " + name + " can't be found. Make sure the name was spelled correctly and try again."
			}
			if w.queued {
				return "A placement request has been queued and it will be executed when the specified area is fully loaded."
			}
			c := ints(f[3:6])
			for p, b := range s {
				w.blocks[cellKey{X: p.X + c[0], Y: p.Y + c[1], Z: p.Z + c[2]}] = b
			}
			return "Loaded a structure of name " + name
		case "delete":
			if _, ok := w.structures[name]; !ok {
				return "The structure " + name + " can't be found. Make sure the name was spelled correctly and try again."
			}
			delete(w.structures, name)
			if w.disk != nil {
				delete(w.disk.structures, name)
			}
			return "Structure " + name + " deleted."
		}
	case "scoreboard":
		if f[1] == "objectives" {
			name := f[3]
			_, ok := w.objectives[name]
			switch {
			case f[2] == "add" && ok:
				return "An objective with the name '" + name + "' already exists"
			case f[2] == "add":
				w.objectives[name] = map[string]int{}
				return "Added new objective '" + name + "' successfully"
			case ok:
				delete(w.objectives, name)
				return "Removed objective '" + name + "' successfully"
			}
			return "No objective was found by the name '" + name + "'"
		}
		who, obj := f[3], f[4]
		scores, ok := w.objectives[obj]
		if !ok {
			return "No objective was found by the name '" + obj + "'"
		}
		v, has := scores[who]
		switch f[2] {
		case "add":
			n, _ := strconv.Atoi(f[5])
			scores[who] = v + n
			return fmt.Sprintf("Added %d to [%s] for %s (now %d)", n, obj, who, v+n)
		case "set":
			scores[who], _ = strconv.Atoi(f[5])
			return "Set"
		case "test":
			if !has {
				return "Player " + who + " has no scores recorded"
			}
			lo, _ := strconv.Atoi(f[5])
			hi, _ := strconv.Atoi(f[6])
			if v < lo || v > hi {
				return fmt.Sprintf("Score %d is NOT in range %d to %d", v, lo, hi)
			}
			return fmt.Sprintf("Score %d is in range %d to %d", v, lo, hi)
		}
	case "time":
		return fmt.Sprintf("Gametime is %d", w.gametime)
	case "tickingarea":
		name := f[len(f)-1]
		if f[1] == "add" {
			if w.areas[name] {
				return "A ticking area with the name " + name + " already exists."
			}
			w.areas[name] = true
			return "Added ticking area"
		}
		delete(w.areas, name)
		return "Removed ticking area(s)"
	case "testfor":
		if strings.Contains(f[1], "dx=4") && w.linger > 0 {
			w.linger--
			return "Found Slate"
		}
		if w.occupied && strings.Contains(f[1], "dx=4") {
			return "Found Pig"
		}
		return "No targets matched selector"
	}
	return ""
}

// execute runs the chain of "if" and "unless" conditions the server was seen
// to accept.
func (w *world) execute(f []string) string {
	if f[1] != "if" && f[1] != "unless" {
		return ""
	}
	i := 1
	for f[i] != "run" {
		var met bool
		kind, n := f[i+1], 6
		switch kind {
		case "score":
			v, has := w.objectives[f[i+3]][f[i+2]]
			lo, hi, ranged := strings.Cut(f[i+5], "..")
			if !ranged {
				hi = lo
			}
			a, _ := strconv.Atoi(lo)
			b, _ := strconv.Atoi(hi)
			met = has && v >= a && v <= b
		case "block":
			c := ints(f[i+2 : i+5])
			met = w.get(cellKey{X: c[0], Y: c[1], Z: c[2]}) == f[i+5]
		}
		if met != (f[i] == "if") {
			return "Execute subcommand " + f[i] + " " + kind + " test failed."
		}
		i += n
	}
	return w.run(f[i+1:])
}

// unguarded is a command without the ownership condition in front of it.
func unguarded(cmd string) string {
	if strings.HasPrefix(cmd, "execute if score ") {
		if _, run, ok := strings.Cut(cmd, " run "); ok {
			return run
		}
	}
	return cmd
}

func (w *world) entrance() *Entrance {
	return &Entrance{
		Console: w,
		Origin:  testOrigin,
		Lights:  true,
		Lift:    true,
		Mob:     "ravager",
		Now:     func() time.Time { return w.clock },
		Sleep:   func(d time.Duration) { w.clock = w.clock.Add(d) },
	}
}

func (w *world) assertPutBack(t *testing.T, before map[cellKey]string) {
	t.Helper()
	after := w.snapshot()
	if !maps.Equal(before, after) {
		diff := 0
		for k := range maps.Keys(merged(before, after)) {
			if before[k] != after[k] {
				if diff < 5 {
					t.Errorf("%v: %q became %q", k, before[k], after[k])
				}
				diff++
			}
		}
		t.Fatalf("%d cells differ", diff)
	}
	if len(w.objectives) != 0 || len(w.areas) != 0 {
		t.Fatalf("left behind: objectives %v, areas %v", w.objectives, w.areas)
	}
}

func merged(a, b map[cellKey]string) map[cellKey]string {
	m := maps.Clone(a)
	maps.Copy(m, b)
	return m
}

func (w *world) sentIndex(prefix string) int {
	return slices.IndexFunc(w.sent, func(c string) bool { return strings.HasPrefix(unguarded(c), prefix) })
}

func TestEntrancePutsEveryBlockBack(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var at *Point
	calls := 0
	if err := w.entrance().Play(func(p *Point) { calls++; at = p }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("summon ran %d times", calls)
	}
	if want := (Point{X: 440, Y: -46, Z: 0}); at == nil || *at != want {
		t.Fatalf("summon at %v, want the foot of the shaft %v", at, want)
	}
	w.assertPutBack(t, before)
}

func TestEntranceSelectorsParse(t *testing.T) {
	w := newWorld()
	var replies []string
	w.fail = func(cmd string) error {
		probe := newWorld()
		if r := probe.run(strings.Fields(cmd)); strings.Contains(r, "Syntax error") {
			replies = append(replies, cmd)
		}
		return nil
	}
	if err := w.entrance().Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	if len(replies) != 0 {
		t.Fatalf("the server would refuse %q", replies)
	}
}

func TestEntranceChangesNothingBeforeItIsSaved(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	lastSave, firstChange := -1, -1
	for i, c := range w.sent {
		c = unguarded(c)
		if strings.HasPrefix(c, "structure save") {
			lastSave = i
		}
		if firstChange < 0 && (strings.HasPrefix(c, "fill") || strings.HasPrefix(c, "setblock")) {
			firstChange = i
		}
	}
	if lastSave < 0 || firstChange < lastSave {
		t.Fatalf("first change at %d, last save at %d", firstChange, lastSave)
	}
}

func TestEntranceLiftSteps(t *testing.T) {
	w := newWorld()
	summonedAt := -1
	e := w.entrance()
	e.Lights = false
	if err := e.Play(func(*Point) { summonedAt = len(w.sent) }); err != nil {
		t.Fatal(err)
	}
	clear := w.sentIndex("tp @a[")
	cage := w.sentIndex("fill 438 -43 -2 442 -39 -2 barrier")
	open := w.sentIndex("fill 439 -46 -1 441 -44 1 air")
	if clear < 0 || cage < clear || open < cage || summonedAt < open {
		t.Fatalf("clear %d, cage %d, open %d, summon %d: wrong order", clear, cage, open, summonedAt)
	}
	// Each step fills one layer, then moves what stands there onto it.
	for _, y := range []int{-46, -45, -44, -43, -42} {
		i := w.sentIndex(fmt.Sprintf("fill 439 %d -1 441 %d 1 ", y, y))
		if i < summonedAt {
			t.Fatalf("layer %d not raised after the summon", y)
		}
		if !strings.Contains(strings.Join(w.sent[i:i+4], "\n"), fmt.Sprintf(" 440.5 %d 0.5", y+1)) {
			t.Errorf("nothing moved onto layer %d: %v", y, w.sent[i:i+4])
		}
	}
}

func TestEntranceLeavesTheLiftShutOnAMob(t *testing.T) {
	w := newWorld()
	w.occupied = true
	before := w.snapshot()
	var at *Point
	e := w.entrance()
	e.Lights = false
	err := e.Play(func(p *Point) { at = p })
	if err == nil || !strings.Contains(err.Error(), "lift") {
		t.Fatalf("err = %v", err)
	}
	if at != nil {
		t.Fatal("summoned into the shaft")
	}
	if w.sentIndex("fill") >= 0 {
		t.Fatal("the lift opened under somebody")
	}
	w.assertPutBack(t, before)
}

func TestEntranceMovesAStragglerAgain(t *testing.T) {
	w := newWorld()
	w.linger = 2
	e := w.entrance()
	e.Lights = false
	var at *Point
	if err := e.Play(func(p *Point) { at = p }); err != nil {
		t.Fatal(err)
	}
	if at == nil {
		t.Fatal("the lift gave up on a player who was only slow to move")
	}
}

func TestLiftFits(t *testing.T) {
	for mob, want := range map[string]bool{
		"ravager": true, "iron_golem": true, "minecraft:ravager": true, "evocation_illager": true,
		"warden": false, "wither": false, "ender_dragon": false, "ghast": false, "gameops:unknown": false,
	} {
		if LiftFits(mob) != want {
			t.Errorf("LiftFits(%q) = %v", mob, !want)
		}
	}
}

func TestEntranceSummonsOnTheFloorWhatTheLiftCannotCarry(t *testing.T) {
	w := newWorld()
	e := w.entrance()
	e.Mob = "warden"
	var at *Point
	calls := 0
	if err := e.Play(func(p *Point) { calls++; at = p }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || at != nil {
		t.Fatalf("calls %d at %v", calls, at)
	}
	if w.sentIndex("fill 439 -46 -1 441 -44 1 air") >= 0 {
		t.Fatal("the lift opened for a warden")
	}
}

func TestEntranceStoppedHalfwayPutsEverythingBack(t *testing.T) {
	full := newWorld()
	if err := full.entrance().Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{1, 10, 40, 60, 90, len(full.sent) / 2, len(full.sent) * 3 / 4} {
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
		_ = e.Play(func(*Point) {})
		w.assertPutBack(t, before)
		cancel()
	}
}

func TestEntranceRidesOutAServerRestart(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	down, seen := 0, false
	w.fail = func(cmd string) error {
		if !seen && strings.HasPrefix(unguarded(cmd), "setblock") {
			seen, down = true, 6
		}
		if down > 0 {
			down--
			return errors.New("container is not running")
		}
		return nil
	}
	if err := w.entrance().Play(func(*Point) {}); err == nil {
		t.Fatal("a show cut short must say so")
	}
	w.assertPutBack(t, before)
}

func TestSecondEntranceDoesNothing(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	var secondSent []string
	var secondErr error
	var secondAt *Point
	secondCalls := 0
	ran := false
	w.fail = func(cmd string) error {
		if !ran && strings.HasPrefix(unguarded(cmd), "setblock") {
			ran = true
			mid := w.snapshot()
			n := len(w.sent)
			secondErr = w.entrance().Play(func(p *Point) { secondCalls++; secondAt = p })
			secondSent = slices.Clone(w.sent[n:])
			if !maps.Equal(mid, w.snapshot()) {
				t.Error("the second start changed blocks")
			}
		}
		return nil
	}
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(secondErr, ErrShowRunning) {
		t.Fatalf("second err = %v", secondErr)
	}
	if secondCalls != 1 || secondAt != nil {
		t.Fatal("a refused entrance must still let the boss appear on the floor")
	}
	for _, c := range secondSent {
		c = unguarded(c)
		for _, p := range []string{"fill", "setblock", "structure", "scoreboard players set", "effect", "tp", "tickingarea remove"} {
			if strings.HasPrefix(c, p) {
				t.Errorf("second start sent %q", c)
			}
		}
	}
	w.assertPutBack(t, before)
}

// forced restores as an operator who knows the director is gone.
func forced(w *world) *Entrance {
	e := w.entrance()
	e.Force = true
	return e
}

// abandoned leaves the world as a director killed during the show would.
func abandoned(t *testing.T) (*world, map[cellKey]string) {
	t.Helper()
	w := newWorld()
	before := w.snapshot()
	dead := false
	sets := 0
	w.fail = func(cmd string) error {
		if strings.HasPrefix(unguarded(cmd), "setblock") {
			sets++
		}
		if sets > 10 {
			dead = true
		}
		if dead {
			return errors.New("killed")
		}
		return nil
	}
	_ = w.entrance().Play(nil)
	w.fail = nil
	if maps.Equal(before, w.snapshot()) || len(w.objectives) != 1 {
		t.Fatal("the fixture did not leave a show half done")
	}
	return w, before
}

func TestRestoreAfterADeadDirector(t *testing.T) {
	w, before := abandoned(t)
	if err := forced(w).Restore(); err != nil {
		t.Fatal(err)
	}
	w.assertPutBack(t, before)
}

func TestRestoreRefusesAnotherOrigin(t *testing.T) {
	w, _ := abandoned(t)
	half := w.snapshot()
	e := forced(w)
	e.Origin.X += 100
	if err := e.Restore(); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("err = %v", err)
	}
	if !maps.Equal(half, w.snapshot()) || len(w.objectives) != 1 {
		t.Fatal("restoring at the wrong place must change nothing and keep the lock")
	}
}

func TestRestoreKeepsTheLockWhenABlockCannotGoBack(t *testing.T) {
	w, _ := abandoned(t)
	w.fail = func(cmd string) error {
		if strings.HasPrefix(unguarded(cmd), "structure load") {
			return errors.New("down for good")
		}
		return nil
	}
	if err := forced(w).Restore(); err == nil {
		t.Fatal("want an error")
	}
	if len(w.objectives) != 1 || len(w.structures) == 0 {
		t.Fatal("the saves and the lock must survive a failed restore")
	}
}

func TestRestoreWithNothingToDo(t *testing.T) {
	w := newWorld()
	if err := w.entrance().Restore(); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.sent {
		if !strings.HasPrefix(c, "scoreboard players test") {
			t.Errorf("sent %q", c)
		}
	}
}

func TestStaleShowIsRestoredByTheNextStart(t *testing.T) {
	w, before := abandoned(t)
	if err := w.entrance().Play(nil); !errors.Is(err, ErrShowRunning) {
		t.Fatalf("a young lock: err = %v", err)
	}
	w.gametime += staleTicks + 1
	if err := w.entrance().Play(nil); err != nil {
		t.Fatal(err)
	}
	w.assertPutBack(t, before)
}

func TestShowTakesTenToFifteenSeconds(t *testing.T) {
	w := newWorld()
	e := w.entrance()
	var dark time.Time
	w.fail = func(cmd string) error {
		if dark.IsZero() && strings.Contains(cmd, "darkness 16") {
			dark = w.clock
		}
		return nil
	}
	start := e.Now()
	var took time.Duration
	if err := e.Play(func(*Point) {
		took = e.Now().Sub(dark)
		if before := dark.Sub(start); before > 8*time.Second {
			t.Errorf("%v of preparing before the show", before)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if took < 10*time.Second || took > 17*time.Second {
		t.Fatalf("boss appears after %v", took)
	}
}

func TestShowLightsStayInsideTheFloor(t *testing.T) {
	cells := LightCells(testOrigin)
	if len(cells) != lightCount {
		t.Fatalf("%d cells", len(cells))
	}
	seen := map[Point]bool{}
	for _, p := range cells {
		d := math.Hypot(float64(p.X-testOrigin.X), float64(p.Z-testOrigin.Z))
		if p.Y != testOrigin.Y || d < 40 || d > 58 || seen[p] {
			t.Errorf("cell %v, %v from the centre", p, d)
		}
		seen[p] = true
	}
}

func TestShowTargets(t *testing.T) {
	for lab, ok := range map[string]bool{
		KnownLab: true,
		"lab":    true,
		"k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0": true,
		"k8s:jdwillmsen-prd/jdwillmsen-fwb-prd-minecraft-bedrock-0":             false,
		"k8s:jdwillmsen-prd/jdwillmsen-fwb-seed-prd-minecraft-bedrock-0":        false,
		"k8s:jdwillmsen-prd/fwb-proving-grounds-0":                              false,
		"k8s:jdwillmsen-prd/jdwillmsen-other-prd-minecraft-bedrock-0":           false,
		"k8s:jdwillmsen-prd/-proving-grounds-0":                                 false,
		"k8s:-prd/jdwillmsen-proving-grounds-0":                                 false,
		"fwb":                                                                   false,
		"":                                                                      false,
	} {
		err := ValidateShowTarget(lab, "minecraft/crew/lab/compose.yaml")
		if (err == nil) != ok {
			t.Errorf("%q: err = %v", lab, err)
		}
	}
	if ValidateShowTarget("lab", "fwb/compose.yaml") == nil {
		t.Error("an FWB compose file was accepted")
	}
}

type sendingWorld struct {
	*world
	sends int
}

func (s *sendingWorld) Send(batch string) error {
	s.sends++
	_, err := s.world.Exec(batch)
	return err
}

// Waiting for each step's reply would stretch the show over a slow console.
func TestShowStepsDoNotWaitForReplies(t *testing.T) {
	w := newWorld()
	s := &sendingWorld{world: w}
	before := w.snapshot()
	e := w.entrance()
	e.Console = s
	if err := e.Play(func(*Point) {}); err != nil {
		t.Fatal(err)
	}
	if s.sends < lightCount/lightGroup {
		t.Fatalf("%d sends", s.sends)
	}
	w.assertPutBack(t, before)
}
