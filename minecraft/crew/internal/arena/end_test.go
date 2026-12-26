package arena

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var quoted = regexp.MustCompile(`name="([^"]+)"`)

// endSim is a server with a squad at home in the Overworld and an End whose
// dragon lives for aliveFor counts of each fight.
type endSim struct {
	list    string
	dims    map[string]int
	pos     map[string]TargetPosition
	dragons int
	// natural is how many dragons the End spawns once a player is in it.
	natural  int
	aliveFor int
	counts   int
	// vanish makes the dragon leave testfor without dying, as out of loaded
	// chunks, where it keeps its entry until a command reaches it.
	vanish, hidden bool
	// outOfReach, when set and true, keeps every command that selects the
	// dragon from it.
	outOfReach func() bool
	// marked is a dragon on the scoreboard, which a killed one leaves only
	// after lingers more reads.
	marked  bool
	lingers int
	// stamp is the fight number the scoreboard holds.
	stamp string
	// dieAt kills a warrior on the dragon count of that number.
	dieAt    map[string][]int
	stuck    bool
	onSummon func()
	// areas are the ticking areas the server took, at most areaRoom.
	areas    []string
	areaRoom int
	// onPlace runs for every crystal a unit is asked to set; an error fails
	// the task.
	onPlace   func() error
	placed    []string
	crystals  int
	summoned  int
	fighting  bool
	cancelled func()
}

func newEndSim() *endSim {
	s := &endSim{
		list:     "There are 3/10 players online:\nRusty, Slate, Tinder",
		dims:     map[string]int{},
		pos:      map[string]TargetPosition{},
		aliveFor: 3,
		areaRoom: 10,
		dieAt:    map[string][]int{},
	}
	for i, n := range []string{"Rusty", "Slate", "Tinder"} {
		s.pos[n] = TargetPosition{X: float64(10 + i), Y: 64, Z: -400}
	}
	return s
}

func (s *endSim) Exec(cmd string) (string, error) {
	name := ""
	if m := quoted.FindStringSubmatch(cmd); m != nil {
		name = m[1]
	}
	switch {
	case cmd == "list":
		return s.list, nil
	case strings.Contains(cmd, "tickingarea add"):
		if len(s.areas) < s.areaRoom {
			s.areas = append(s.areas, cmd[strings.LastIndex(cmd, " ")+1:])
		}
	case cmd == "tickingarea list all-dimensions":
		return strings.Join(s.areas, "\n"), nil
	case strings.HasPrefix(cmd, "querytarget "):
		p := s.pos[name]
		return fmt.Sprintf(`[{"dimension":%d,"position":{"x":%g,"y":%g,"z":%g}}]`, s.dims[name], p.X, p.Y+eyeHeight, p.Z), nil
	case strings.HasPrefix(cmd, "execute as "):
		f := strings.Fields(cmd)
		dim := map[string]int{"overworld": 0, "nether": 1, "the_end": 2}[f[4]]
		if s.stuck && dim == dimEnd {
			return "", nil
		}
		x, _ := strconv.ParseFloat(f[8], 64)
		y, _ := strconv.ParseFloat(f[9], 64)
		z, _ := strconv.ParseFloat(f[10], 64)
		s.dims[name], s.pos[name] = dim, TargetPosition{X: x, Y: y, Z: z}
		if dim == dimEnd && s.natural > 0 {
			s.dragons, s.natural = s.natural, 0
		}
	case strings.Contains(cmd, "spreadplayers"):
		p := s.pos[name]
		p.Y = 62
		s.pos[name] = p
	case strings.Contains(cmd, "summon ender_dragon"):
		s.dragons++
		s.summoned++
		s.counts = 0
		if s.onSummon != nil {
			s.onSummon()
		}
	case cmd == "kill @e[type=ender_dragon]":
		if s.outOfReach == nil || !s.outOfReach() {
			s.dragons, s.hidden = 0, false
		}
	case cmd == "scoreboard players set @e[type=ender_dragon] crew_dragon 1":
		s.marked = s.dragons > 0
	case cmd == "scoreboard players test * crew_dragon 1 1":
		if s.marked && s.dragons == 0 && !s.hidden {
			if s.lingers > 0 {
				s.lingers--
			} else {
				s.marked = false
			}
		}
		if s.marked {
			return "Score 1 is in range 1 to 1", nil
		}
		return "There are no tracked players on the scoreboard", nil
	case strings.HasPrefix(cmd, "scoreboard players set crew_dragon_fight crew_dragon_run "):
		s.stamp = cmd[strings.LastIndex(cmd, " ")+1:]
	case strings.HasPrefix(cmd, "scoreboard players test crew_dragon_fight crew_dragon_run "):
		if f := strings.Fields(cmd); s.stamp == f[len(f)-1] {
			return fmt.Sprintf("Score %s is in range %s to %s", s.stamp, s.stamp, s.stamp), nil
		}
		return "No crew_dragon_run score for crew_dragon_fight found", nil
	case cmd == "kill @e[type=ender_crystal]":
		s.fighting, s.counts, s.crystals = true, 0, 0
	case strings.Contains(cmd, "testforblock 3 "):
		if strings.Contains(cmd, "testforblock 3 64 0 bedrock") {
			return "Successfully found the block at 3,64,0.", nil
		}
		return "The block at 3,0,0 is Air (expected: Bedrock).", nil
	case cmd == "testfor @e[type=ender_dragon]":
		s.counts++
		for n, at := range s.dieAt {
			for i, c := range at {
				if s.fighting && c == s.counts {
					s.dims[n] = dimOverworld
					s.dieAt[n] = append(at[:i:i], at[i+1:]...)
				}
			}
		}
		if s.dragons > 0 && s.counts > s.aliveFor {
			s.dragons = 0
			s.hidden = s.vanish
		}
		if s.dragons == 0 || s.outOfReach != nil && s.outOfReach() {
			return "[2026-10-23 12:00:00:000 ERROR] No targets matched selector", nil
		}
		return "Found " + strings.Repeat("Ender Dragon, ", s.dragons-1) + "Ender Dragon", nil
	}
	return "", nil
}

// Run is the unit task API: the fourth crystal brings the dragon back.
func (s *endSim) Run(_ context.Context, unit string, body []byte) error {
	if s.onPlace != nil {
		if err := s.onPlace(); err != nil {
			return err
		}
	}
	s.placed = append(s.placed, unit+" "+string(body))
	if s.crystals++; s.crystals == 4 {
		s.dragons++
		s.counts = 0
	}
	return nil
}

func newDragonTest(f *FakeConsole) *DragonTest {
	clock := newFakeClock()
	return &DragonTest{
		SummonFallback: true,
		Console:        f,
		Warriors:       []string{"Rusty", "Slate", "Tinder"},
		CrewNames:      DefaultCrewNames,
		Runs:           1,
		Timeout:        time.Minute,
		Poll:           5 * time.Second,
		Settle:         25 * time.Second,
		Now:            clock.Now,
		Sleep:          clock.Sleep,
	}
}

func assertHome(t *testing.T, s *endSim) {
	t.Helper()
	for i, n := range []string{"Rusty", "Slate", "Tinder"} {
		want := TargetPosition{X: float64(10 + i), Y: 64, Z: -400}
		got := s.pos[n]
		got.Y = float64(int(got.Y*100+0.5)) / 100
		if s.dims[n] != dimOverworld || got != want {
			t.Errorf("%s ended in dimension %d at %+v, want home %+v", n, s.dims[n], got, want)
		}
	}
}

func TestDragonRunsKillTheNaturalDragonThenRespawnIt(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Tasks, d.Runs, d.SummonFallback = s, 3, false
	recs, err := d.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("%d records, want 3", len(recs))
	}
	for i, r := range recs {
		how := DragonRespawned
		if i == 0 {
			how = DragonAlive
		}
		if r.Outcome != BossKilled || r.Boss != "ender_dragon" || r.Run != i+1 || r.Seconds <= 0 || r.Dragon != how {
			t.Errorf("record %d = %+v", i, r)
		}
	}
	// The first run fights the End's own; only the two after it need one.
	if s.summoned != 0 || len(s.placed) != 8 {
		t.Fatalf("summoned %d, placed %v", s.summoned, s.placed)
	}
	if f.Count("kill @e[type=xp_orb,x=0,y=64,z=0,r=12]") != 8 {
		t.Errorf("the dragon's experience was not cleared before each crystal:\n%s", strings.Join(f.Cmds, "\n"))
	}
	if want := `Rusty {"template":"place_crystal","block":{"x":3,"y":64,"z":0}}`; s.placed[0] != want {
		t.Errorf("first placement = %s, want %s", s.placed[0], want)
	}
	if f.Count("fill -3 65 -3 3 65 3 air replace fire") != 2 || f.Count(`effect @a[name="Rusty",tag=!crew_draining] resistance 0`) != 2 {
		t.Errorf("the rim was not cleared of fire, or crystals were left:\n%s", strings.Join(f.Cmds, "\n"))
	}
	if f.Count("tickingarea add") != 4 || f.Count("tickingarea remove") != 8 {
		t.Errorf("ticking areas not added and removed:\n%s", strings.Join(f.Cmds, "\n"))
	}
	assertHome(t, s)
}

func TestDragonStopsTheSeriesWhenTheRespawnFails(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	s.onPlace = func() error { return errors.New("task failed: no dice") }
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Tasks, d.Runs, d.SummonFallback = s, 3, false
	recs, err := d.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not respawned") || !strings.Contains(err.Error(), "no dice") {
		t.Fatalf("Run error = %v", err)
	}
	if len(recs) != 1 || s.summoned != 0 {
		t.Errorf("records %v, summoned %d", recs, s.summoned)
	}
	assertHome(t, s)
}

func TestDragonSummonsOnlyWhenAskedToFallBack(t *testing.T) {
	s := newEndSim()
	f := &FakeConsole{Respond: s.Exec}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Dragon != DragonSummoned || s.summoned != 1 {
		t.Fatalf("Run = %+v, %v; summoned %d", recs, err, s.summoned)
	}
	assertHome(t, s)
}

func TestDragonRefusesTwoDragons(t *testing.T) {
	s := newEndSim()
	s.dragons = 2
	f := &FakeConsole{Respond: s.Exec}
	recs, err := newDragonTest(f).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "want exactly one") {
		t.Fatalf("Run error = %v", err)
	}
	if len(recs) != 0 || s.summoned != 0 {
		t.Errorf("recs %v, summoned %d", recs, s.summoned)
	}
	assertHome(t, s)
}

func TestDragonCountsEachDeathAndSendsTheWarriorBack(t *testing.T) {
	s := newEndSim()
	s.natural, s.aliveFor = 1, 6
	s.dieAt["Slate"] = []int{2, 4}
	f := &FakeConsole{Respond: s.Exec}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := map[string]int{"Rusty": 0, "Slate": 2, "Tinder": 0, "total": 2}
	if !reflect.DeepEqual(recs[0].Deaths, want) || recs[0].Outcome != BossKilled {
		t.Errorf("record = %+v, want deaths %v", recs[0], want)
	}
	assertHome(t, s)
}

func TestDragonWipeAndTimeoutStartTheNextRunOnAWholeDragon(t *testing.T) {
	s := newEndSim()
	s.aliveFor = 1000
	for _, n := range []string{"Rusty", "Slate", "Tinder"} {
		s.dieAt[n] = []int{2}
	}
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Runs = 2
	recs, err := d.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if recs[0].Outcome != BossWipe || recs[1].Outcome != BossTimeout {
		t.Fatalf("outcomes = %s, %s; want wipe, timeout", recs[0].Outcome, recs[1].Outcome)
	}
	if recs[0].Deaths["total"] != 3 {
		t.Errorf("wipe deaths = %v", recs[0].Deaths)
	}
	if f.Count("kill @e[type=ender_dragon]") != 2 || s.summoned != 2 {
		t.Errorf("the wounded dragon was not replaced: summoned %d", s.summoned)
	}
	assertHome(t, s)
}

func TestDragonBringsTheSquadHomeWhenInterrupted(t *testing.T) {
	s := newEndSim()
	s.aliveFor = 1000
	ctx, cancel := context.WithCancel(context.Background())
	s.onSummon = cancel
	f := &FakeConsole{Respond: s.Exec}
	recs, err := newDragonTest(f).Run(ctx)
	if !errors.Is(err, context.Canceled) || len(recs) != 0 {
		t.Fatalf("Run = %v, %v; want an interrupted run with no record", recs, err)
	}
	assertHome(t, s)
}

func TestDragonBringsTheSquadHomeWhenAUnitCannotBePlaced(t *testing.T) {
	s := newEndSim()
	s.stuck = true
	// The second unit never leaves; the first was already moved and must
	// still come back.
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		s.stuck = strings.Contains(cmd, `"Slate"`)
		return s.Exec(cmd)
	}}
	if _, err := newDragonTest(f).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Slate did not reach") {
		t.Fatalf("Run error = %v", err)
	}
	assertHome(t, s)
}

func TestDragonMovesNobodyWhileAStrangerIsOnline(t *testing.T) {
	s := newEndSim()
	s.list = "There are 2/10 players online:\nRusty, Steve99"
	f := &FakeConsole{Respond: s.Exec}
	_, err := newDragonTest(f).Run(context.Background())
	var busy *NotAloneError
	if !errors.As(err, &busy) {
		t.Fatalf("Run error = %v, want a refusal", err)
	}
	if len(f.Cmds) != 1 {
		t.Errorf("a refused test touched the server: %v", f.Cmds)
	}
}

func TestDragonOnlyMovesCrew(t *testing.T) {
	f := &FakeConsole{}
	d := newDragonTest(f)
	d.Warriors = []string{"Steve99"}
	if _, err := d.Run(context.Background()); err == nil || len(f.Cmds) != 0 {
		t.Errorf("Run = %v after %v; want a refusal before any command", err, f.Cmds)
	}
}

func TestParseUnitPlaceReadsBedrockReplies(t *testing.T) {
	out := "[2026-12-25 00:00:00:000 INFO] Target data: [\n   {\n      \"dimension\" : 2,\n      \"position\" : {\n         \"x\" : 0.5,\n         \"y\" : 63.62,\n         \"z\" : 21.5\n      }\n   }\n]\n"
	p, err := parseUnitPlace(out)
	if err != nil || p.Dimension != dimEnd || p.Position.Y < 61.99 || p.Position.Y > 62.01 {
		t.Errorf("parseUnitPlace = %+v, %v", p, err)
	}
}

func TestDragonStopsWhenTheServerRefusesATickingArea(t *testing.T) {
	s := newEndSim()
	s.areaRoom = 3
	f := &FakeConsole{Respond: s.Exec}
	recs, err := newDragonTest(f).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "crew-dragon-3") || len(recs) != 0 {
		t.Fatalf("Run = %v, %v", recs, err)
	}
	if f.Count("crew-arena") != 0 || f.Count("spreadplayers") != 0 {
		t.Errorf("touched the arena's areas or moved the squad:\n%s", strings.Join(f.Cmds, "\n"))
	}
	assertHome(t, s)
}

func TestDragonDoesNotReadSilenceAboutTheSquadAsAWipe(t *testing.T) {
	s := newEndSim()
	s.natural, s.aliveFor = 1, 6
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		// Nobody can be located for one whole poll of the fight.
		if s.fighting && s.counts == 2 && strings.HasPrefix(cmd, "querytarget ") {
			return "", ErrNoReply
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Outcome != BossKilled || recs[0].Deaths["total"] != 0 {
		t.Fatalf("Run = %+v, %v; want a kill with no deaths", recs, err)
	}
	assertHome(t, s)
}

func TestDragonDoesNotStrandAWarriorOverASilentConsole(t *testing.T) {
	s := newEndSim()
	s.aliveFor = 6
	s.dieAt["Slate"] = []int{2}
	moves := 0
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if s.fighting && s.counts >= 2 && strings.Contains(cmd, `execute as @a[name="Slate",tag=!crew_draining] in the_end`) {
			moves++
		}
		// The dead warrior is sent back, and the check of it goes unheard.
		if s.counts == 2 && moves == 1 && strings.HasPrefix(cmd, "querytarget ") && strings.Contains(cmd, "Slate") {
			return "", ErrNoReply
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Deaths["Slate"] != 1 {
		t.Fatalf("Run = %+v, %v", recs, err)
	}
	if moves != 1 {
		t.Errorf("Slate was sent back %d times, want once", moves)
	}
	assertHome(t, s)
}

// late answers cmd only when it is waited for again.
func late(s *endSim, cmd string) (string, error) {
	return "", &Unanswered{Cmd: cmd, Again: func() (string, error) { return s.Exec(cmd) }}
}

func TestDragonWaitsForALateTickingAreaList(t *testing.T) {
	s := newEndSim()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "tickingarea list all-dimensions" {
			return late(s, cmd)
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil || len(recs) != 1 {
		t.Fatalf("Run = %+v, %v", recs, err)
	}
	assertHome(t, s)
}

func TestDragonWaitsForALateAnswerAboutTheRim(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.Contains(cmd, "testforblock 3 64 0 bedrock") {
			return late(s, cmd)
		}
		return s.Exec(cmd)
	}}
	d := newDragonTest(f)
	d.Tasks, d.Runs, d.SummonFallback = s, 2, false
	recs, err := d.Run(context.Background())
	if err != nil || len(recs) != 2 || recs[1].Dragon != DragonRespawned {
		t.Fatalf("Run = %+v, %v", recs, err)
	}
	assertHome(t, s)
}

func TestDragonSummonsNothingItCouldNotCount(t *testing.T) {
	s := newEndSim()
	counts := 0
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		// The first count is answered, then the console falls silent.
		if strings.HasPrefix(cmd, "testfor ") {
			if counts++; counts > zeroReads {
				return "", ErrNoReply
			}
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err == nil || len(recs) != 0 || s.summoned != 0 {
		t.Fatalf("Run = %+v, %v; summoned %d, want none", recs, err, s.summoned)
	}
	assertHome(t, s)
}

// killed stands for a run that died with the squad in the End.
func TestDragonBringsBackASquadAnEarlierRunLeft(t *testing.T) {
	state := filepath.Join(t.TempDir(), "homes.json")
	first := newEndSim()
	d := newDragonTest(&FakeConsole{Respond: first.Exec})
	d.StateFile, d.Lab = state, "lab"
	if _, _, err := func() (homesFile, bool, error) {
		d.d = &Director{Console: d.Console, Now: d.Now, Sleep: d.Sleep}
		return d.homes()
	}(); err != nil {
		t.Fatal(err)
	}

	s := newEndSim()
	for _, n := range d.Warriors {
		s.dims[n], s.pos[n] = dimEnd, TargetPosition{X: 0, Y: 62, Z: 24}
	}
	s.dragons = 1
	f := &FakeConsole{Respond: s.Exec}
	next := newDragonTest(f)
	next.StateFile, next.Lab, next.Tasks = state, "lab", s
	if _, err := next.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.Count("kill @e[type=ender_dragon]") != 1 {
		t.Error("the dragon the earlier run left was not replaced")
	}
	assertHome(t, s)
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the homes are still on file: %v", err)
	}
}

func TestDragonKillsTheLeftoverDragonWhenTheNextRunFailsEarly(t *testing.T) {
	state := filepath.Join(t.TempDir(), "homes.json")
	d := newDragonTest(&FakeConsole{Respond: newEndSim().Exec})
	d.StateFile, d.d = state, &Director{Console: d.Console, Now: d.Now, Sleep: d.Sleep}
	if _, _, err := d.homes(); err != nil {
		t.Fatal(err)
	}

	s := newEndSim()
	s.dragons, s.areaRoom = 1, 0
	f := &FakeConsole{Respond: s.Exec}
	next := newDragonTest(f)
	next.StateFile = state
	if _, err := next.Run(context.Background()); err == nil {
		t.Fatal("Run succeeded with no ticking area")
	}
	if f.Count("kill @e[type=ender_dragon]") != 1 {
		t.Errorf("the dragon the earlier run left was kept:\n%s", strings.Join(f.Cmds, "\n"))
	}
	// The End never loaded, so the next run must still know of that dragon,
	// with nobody left to bring back.
	data, err := os.ReadFile(state)
	if err != nil || !strings.Contains(string(data), `"leftover_dragon":true`) || strings.Contains(string(data), "Rusty") {
		t.Fatalf("state = %s, %v; want the leftover dragon alone", data, err)
	}

	again := newEndSim()
	again.dragons = 1
	g := &FakeConsole{Respond: again.Exec}
	third := newDragonTest(g)
	third.StateFile, third.Tasks = state, again
	if _, err := third.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g.Count("kill @e[type=ender_dragon]") != 1 {
		t.Error("the leftover dragon was not replaced once the End loaded")
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file outlived its dragon: %v", err)
	}
}

func TestDragonReadsStateFilesWithAndWithoutTheLeftoverFlag(t *testing.T) {
	away := `"homes":{"Flint":{"Dimension":0}}`
	for name, tc := range map[string]struct {
		file  string
		kills int
	}{
		"older file, a unit still away": {`{"lab":"",` + away + `}`, 1},
		"a unit away, the dragon fine":  {`{"lab":"",` + away + `,"leftover_dragon":false}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "homes.json")
			if err := os.WriteFile(state, []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			s := newEndSim()
			s.natural = 1
			f := &FakeConsole{Respond: s.Exec}
			d := newDragonTest(f)
			d.StateFile, d.Tasks = state, s
			if _, err := d.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := f.Count("kill @e[type=ender_dragon]"); got != tc.kills {
				t.Errorf("killed the dragon %d times, want %d", got, tc.kills)
			}
			data, err := os.ReadFile(state)
			if err != nil || !strings.Contains(string(data), "Flint") || strings.Contains(string(data), `"leftover_dragon":true`) {
				t.Errorf("state = %s, %v; want Flint alone and no leftover dragon", data, err)
			}
		})
	}
}

func TestDragonKeepsAKillThatAnInterruptFollows(t *testing.T) {
	cases := map[string]struct {
		// at is the reply the stop lands with.
		at   string
		want string
	}{
		"after the entry proved it":     {"There are no tracked players", BossKilled},
		"before anything has proved it": {"No targets", BossFailed},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural = 1
			ctx, cancel := context.WithCancel(context.Background())
			f := &FakeConsole{Respond: func(cmd string) (string, error) {
				out, err := s.Exec(cmd)
				if s.fighting && strings.Contains(out, tc.at) {
					cancel()
				}
				return out, err
			}}
			recs, err := newDragonTest(f).Run(ctx)
			if !errors.Is(err, context.Canceled) || len(recs) != 1 || recs[0].Outcome != tc.want {
				t.Fatalf("Run = %+v, %v; want %s", recs, err, tc.want)
			}
			assertHome(t, s)
		})
	}
}

func TestDragonCountsAKillOnlyOnceTheScoreboardEntryGoes(t *testing.T) {
	cases := map[string]struct {
		set  func(*endSim)
		want string
		// log names both what testfor and the scoreboard said, when they
		// cannot prove a kill.
		log string
	}{
		"the entry has gone":            {set: func(s *endSim) { s.natural = 1 }, want: BossKilled},
		"the entry goes late":           {set: func(s *endSim) { s.natural, s.lingers = 1, 5 }, want: BossKilled},
		"a summoned dragon":             {set: func(*endSim) {}, want: BossKilled},
		"a dragon out of sight, alive":  {set: func(s *endSim) { s.natural, s.vanish = 1, true }, want: BossUnknown, log: "testfor finds no dragon, but crew_dragon still holds its entry"},
		"the scoreboard has been wiped": {set: func(s *endSim) { s.natural = 1 }, want: BossUnknown, log: "testfor finds no dragon, but the crew_dragon objective is gone"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			tc.set(s)
			f := &FakeConsole{Respond: func(cmd string) (string, error) {
				if strings.HasPrefix(tc.log, "testfor finds no dragon, but the") && s.fighting && s.dragons == 0 && strings.HasPrefix(cmd, "scoreboard players test ") {
					return "No objective was found by the name 'crew_dragon'", nil
				}
				return s.Exec(cmd)
			}}
			var out strings.Builder
			d := newDragonTest(f)
			d.Out = &out
			recs, err := d.Run(context.Background())
			if err != nil || len(recs) != 1 || recs[0].Outcome != tc.want {
				t.Fatalf("recs %+v, err %v, want %s", recs, err, tc.want)
			}
			if tc.log != "" && !strings.Contains(out.String(), tc.log) {
				t.Errorf("the log does not say %q:\n%s", tc.log, out.String())
			}
			if f.Count("end_portal") == 0 || f.Count("testforblock 1 64 0 end_portal") != 0 {
				t.Errorf("want the exit portal cleared and never read:\n%s", strings.Join(f.Cmds, "\n"))
			}
			assertHome(t, s)
		})
	}
}

func TestDragonLooksAgainForADragonThatDiedAsTheFightEnded(t *testing.T) {
	wipe := func(s *endSim) {
		for _, n := range []string{"Rusty", "Slate", "Tinder"} {
			s.dieAt[n] = []int{2}
		}
		s.aliveFor = 2
	}
	cases := map[string]struct {
		set     func(*endSim)
		want    string
		seconds float64
	}{
		"the last warrior and the dragon at once": {wipe, BossKilled, 10},
		// A minute's fight at one look every five seconds.
		"the timeout and the dragon at once": {func(s *endSim) { s.aliveFor = 12 }, BossKilled, 60},
		"a wipe as the dragon leaves sight":  {func(s *endSim) { wipe(s); s.vanish = true }, BossUnknown, 10},
		"a wipe the dragon outlives":         {func(s *endSim) { wipe(s); s.aliveFor = 1000 }, BossWipe, 10},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural = 1
			tc.set(s)
			recs, err := newDragonTest(&FakeConsole{Respond: s.Exec}).Run(context.Background())
			if err != nil || len(recs) != 1 || recs[0].Outcome != tc.want || recs[0].Seconds != tc.seconds {
				t.Fatalf("Run = %+v, %v; want %s after %vs", recs, err, tc.want, tc.seconds)
			}
		})
	}
}

func TestDragonKeepsTheResultWhenLookingAgainFails(t *testing.T) {
	// at is how many dragon counts came before the second look.
	wipe := func(s *endSim) {
		for _, n := range []string{"Rusty", "Slate", "Tinder"} {
			s.dieAt[n] = []int{2}
		}
	}
	cases := map[string]struct {
		set       func(*endSim)
		at        int
		want      string
		interrupt bool
		// entry lands the stop as the look's wait for the entry reads it.
		entry bool
	}{
		"the console dies after a wipe":   {set: wipe, at: 2, want: BossWipe},
		"the console dies after time":     {set: func(*endSim) {}, at: 12, want: BossTimeout},
		"a stop lands after a wipe":       {set: wipe, at: 2, want: BossWipe, interrupt: true},
		"a stop lands as the entry waits": {set: func(s *endSim) { wipe(s); s.aliveFor, s.lingers = 2, 5 }, want: BossWipe, interrupt: true, entry: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural, s.aliveFor = 1, 1000
			tc.set(s)
			ctx, cancel := context.WithCancel(context.Background())
			f := &FakeConsole{Respond: func(cmd string) (string, error) {
				due := s.counts == tc.at && strings.HasPrefix(cmd, "testfor ")
				if tc.entry {
					due = s.dragons == 0 && strings.HasPrefix(cmd, "scoreboard players test * ")
				}
				if s.fighting && due {
					if !tc.interrupt {
						return "", errors.New("console gone")
					}
					cancel()
				}
				return s.Exec(cmd)
			}}
			recs, err := newDragonTest(f).Run(ctx)
			if err == nil || len(recs) != 1 || recs[0].Outcome != tc.want {
				t.Fatalf("Run = %+v, %v; want %s and an error", recs, err, tc.want)
			}
		})
	}
}

// A server killed without saving comes back with neither the dragon, its entry
// nor this fight's number.
func TestDragonCountsNoKillAfterTheWorldRolledBack(t *testing.T) {
	rollBack := func(s *endSim) {
		s.dragons, s.marked, s.stamp = 0, false, ""
	}
	cases := map[string]struct {
		at   string
		set  func(*endSim)
		lost func(s *endSim)
	}{
		"between two looks": {at: "testfor ", lost: rollBack},
		"during the unit reads": {at: "querytarget ", lost: func(s *endSim) {
			rollBack(s)
			for _, n := range []string{"Rusty", "Slate", "Tinder"} {
				s.dims[n] = dimOverworld
			}
		}},
		"back to an earlier fight's number": {at: "testfor ", lost: func(s *endSim) {
			rollBack(s)
			s.stamp = "1"
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural, s.aliveFor = 1, 1000
			lost := false
			var out strings.Builder
			d := newDragonTest(&FakeConsole{Respond: func(cmd string) (string, error) {
				if !lost && s.fighting && s.counts == 2 && strings.HasPrefix(cmd, tc.at) {
					lost = true
					tc.lost(s)
				}
				return s.Exec(cmd)
			}})
			d.Out = &out
			recs, err := d.Run(context.Background())
			if err != nil || len(recs) != 1 || recs[0].Outcome != BossUnknown {
				t.Fatalf("Run = %+v, %v; want one unknown run", recs, err)
			}
			if !strings.Contains(out.String(), "crew_dragon_run no longer holds this fight's number") {
				t.Errorf("the log does not say why:\n%s", out.String())
			}
		})
	}
}

func TestDragonStampsTheFightAfterTheEntryAndAnewEachTime(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Tasks, d.Runs, d.SummonFallback = s, 2, false
	if _, err := d.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var stamps []string
	entry := -1
	for i, cmd := range f.Cmds {
		if cmd == "scoreboard players set @e[type=ender_dragon] crew_dragon 1" {
			entry = i
		}
		if v, ok := strings.CutPrefix(cmd, "scoreboard players set crew_dragon_fight crew_dragon_run "); ok {
			if entry < 0 {
				t.Error("the number was written before the dragon's entry")
			}
			stamps, entry = append(stamps, v), -1
		}
	}
	add := slices.Index(f.Cmds, "scoreboard objectives add crew_dragon_run dummy")
	if add < 0 || add > slices.IndexFunc(f.Cmds, func(c string) bool { return strings.HasPrefix(c, "scoreboard players set crew_dragon_fight ") }) {
		t.Errorf("the number's objective was not added before it was written")
	}
	if len(stamps) != 2 || stamps[0] == stamps[1] {
		t.Errorf("fight numbers %v, want two that differ", stamps)
	}
}

func TestDragonFightsNothingWithoutItsNumberOnTheScoreboard(t *testing.T) {
	for name, reply := range map[string]struct {
		out string
		err error
	}{
		"not taken":  {out: "No crew_dragon_run score for crew_dragon_fight found"},
		"unreadable": {err: errors.New("console gone")},
	} {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural = 1
			recs, err := newDragonTest(&FakeConsole{Respond: func(cmd string) (string, error) {
				if strings.HasPrefix(cmd, "scoreboard players test crew_dragon_fight ") {
					return reply.out, reply.err
				}
				return s.Exec(cmd)
			}}).Run(context.Background())
			if err == nil || len(recs) != 0 {
				t.Fatalf("Run = %+v, %v; want an error and no run", recs, err)
			}
		})
	}
}

// duringTheWait runs at once, then as the wait for the entry reads it.
func duringTheWait(s *endSim, at func()) *FakeConsole {
	return &FakeConsole{Respond: func(cmd string) (string, error) {
		if s.fighting && s.dragons == 0 && strings.HasPrefix(cmd, "scoreboard players test ") {
			at()
		}
		return s.Exec(cmd)
	}}
}

func TestDragonRecordsAnInterruptDuringTheEntryWaitAsAborted(t *testing.T) {
	s := newEndSim()
	s.natural, s.lingers = 1, 5
	ctx, cancel := context.WithCancel(context.Background())
	recs, err := newDragonTest(duringTheWait(s, cancel)).Run(ctx)
	if !errors.Is(err, context.Canceled) || len(recs) != 1 || recs[0].Outcome != BossFailed {
		t.Fatalf("Run = %+v, %v; want one aborted run", recs, err)
	}
	assertHome(t, s)
}

func TestDragonReportsAPlayerWhoJoinsDuringTheEntryWait(t *testing.T) {
	s := newEndSim()
	s.natural, s.lingers = 1, 3
	f := duringTheWait(s, func() { s.list = "There are 4/10 players online:\nRusty, Slate, Tinder, Steve99" })
	recs, err := newDragonTest(f).Run(context.Background())
	var busy *NotAloneError
	if !errors.As(err, &busy) || len(recs) != 1 || recs[0].Outcome != BossKilled {
		t.Fatalf("Run = %+v, %v; want the kill and the stranger", recs, err)
	}
	assertHome(t, s)
}

// The wait for the entry is no part of the kill time.
func TestDragonTimesAKillToWhenTheDragonWent(t *testing.T) {
	seconds := func(lingers int) float64 {
		s := newEndSim()
		s.natural, s.lingers = 1, lingers
		recs, err := newDragonTest(&FakeConsole{Respond: s.Exec}).Run(context.Background())
		if err != nil || len(recs) != 1 || recs[0].Outcome != BossKilled {
			t.Fatalf("recs %+v, err %v", recs, err)
		}
		return recs[0].Seconds
	}
	if at, later := seconds(0), seconds(5); at != later {
		t.Errorf("kill time %v with a lingering entry, %v without", later, at)
	}
}

func TestDragonKeepsTheHomesOfAUnitItCouldNotReturn(t *testing.T) {
	s := newEndSim()
	lost := false
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if lost && strings.Contains(cmd, `execute as @a[name="Slate"] in overworld`) {
			return "", errors.New("console gone")
		}
		lost = lost || strings.Contains(cmd, "testfor @e[type=ender_dragon]")
		return s.Exec(cmd)
	}}
	d := newDragonTest(f)
	d.StateFile = filepath.Join(t.TempDir(), "homes.json")
	if _, err := d.Run(context.Background()); err == nil {
		t.Fatal("Run succeeded with Slate still away")
	}
	data, err := os.ReadFile(d.StateFile)
	if err != nil || !strings.Contains(string(data), "Slate") || strings.Contains(string(data), "Rusty") {
		t.Errorf("state = %s, %v; want Slate alone", data, err)
	}
}

func TestDragonCountsAWarriorThatCannotBeSentBackAsDown(t *testing.T) {
	s := newEndSim()
	s.natural, s.aliveFor = 1, 6
	s.dieAt["Slate"] = []int{2}
	fought := false
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		fought = fought || strings.Contains(cmd, "testfor @e[type=ender_dragon]")
		if fought && strings.Contains(cmd, `execute as @a[name="Slate",tag=!crew_draining] in the_end`) {
			return "", nil
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Deaths["Slate"] != 1 || recs[0].Outcome != BossKilled {
		t.Fatalf("Run = %+v, %v", recs, err)
	}
	assertHome(t, s)
}

func TestDragonRecordsAFightThatFailsAndKillsTheWoundedDragon(t *testing.T) {
	s := newEndSim()
	s.aliveFor, s.natural = 1000, 1
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if s.counts >= 2 && strings.HasPrefix(cmd, "testfor ") {
			return "", errors.New("console gone")
		}
		return s.Exec(cmd)
	}}
	d := newDragonTest(f)
	var logged []BossRecord
	d.Record = func(r BossRecord) error { logged = append(logged, r); return nil }
	recs, err := d.Run(context.Background())
	if err == nil || len(recs) != 1 || recs[0].Outcome != BossFailed || len(logged) != 1 {
		t.Fatalf("Run = %+v, %v, logged %d", recs, err, len(logged))
	}
	if f.Count("kill @e[type=ender_dragon]") != 1 {
		t.Errorf("the wounded dragon was left:\n%s", strings.Join(f.Cmds, "\n"))
	}
	assertHome(t, s)
}

func TestDragonProtectsThePlacingUnitOnlyWhileItPlaces(t *testing.T) {
	for name, interrupt := range map[string]bool{"respawned": false, "interrupted": true} {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if interrupt {
				s.onPlace = func() error {
					if len(s.placed) == 1 {
						cancel()
						return context.Canceled
					}
					return nil
				}
			}
			f := &FakeConsole{Respond: s.Exec}
			d := newDragonTest(f)
			d.Tasks, d.SummonFallback = s, false
			_, err := d.Run(ctx)
			if (err != nil) != interrupt {
				t.Fatalf("Run = %v", err)
			}
			on, off := -1, -1
			for i, cmd := range f.Cmds {
				if cmd == `effect @a[name="Rusty",tag=!crew_draining] resistance 60 255 true` {
					on = i
				}
				if cmd == `effect @a[name="Rusty",tag=!crew_draining] resistance 0` {
					off = i
				}
			}
			if on < 0 || off < on || f.Count(`clear @a[name="Rusty",tag=!crew_draining] end_crystal`) < 2 {
				t.Errorf("resistance on at %d, off at %d:\n%s", on, off, strings.Join(f.Cmds, "\n"))
			}
		})
	}
}

func TestLabGuardsOfTheDragonRun(t *testing.T) {
	const pod = "k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0"
	if ValidateLabContext(pod, "admin@core\n") != nil || ValidateLabContext("lab", "other") != nil || ValidateLabContext(pod, "admin@other") == nil {
		t.Error("kube context guard")
	}
	for _, host := range []string{"localhost", "127.0.0.1", "crew-01", "crew-01.jdwillmsen-prd.svc.cluster.local"} {
		if err := ValidateLabTaskHost(host); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, host := range []string{"crew-01.fwb-prd", "10.0.0.7", "example.com", "crew-01.jdwillmsen-prd.evil.com", "crew-23", "crew-23.jdwillmsen-prd.svc.cluster.local"} {
		if ValidateLabTaskHost(host) == nil {
			t.Errorf("%s accepted", host)
		}
	}
}

// outlasted runs a fight the dragon survives, where reached says whether a
// command still gets to it once the fight is over.
func outlasted(t *testing.T, runs int, reached func(f *FakeConsole) bool) (*DragonTest, *FakeConsole, []BossRecord, error) {
	t.Helper()
	s := newEndSim()
	s.natural, s.aliveFor = 1, 1000
	f := &FakeConsole{}
	over := false
	s.outOfReach = func() bool { return over && !reached(f) }
	f.Respond = func(cmd string) (string, error) {
		// The first kill comes once the fight has timed out.
		over = over || cmd == "kill @e[type=ender_dragon]"
		return s.Exec(cmd)
	}
	d := newDragonTest(f)
	d.Runs, d.StateFile = runs, filepath.Join(t.TempDir(), "homes.json")
	recs, err := d.Run(context.Background())
	assertHome(t, s)
	return d, f, recs, err
}

func never(*FakeConsole) bool { return false }

func assertLeftover(t *testing.T, state string, want bool) {
	t.Helper()
	data, err := os.ReadFile(state)
	if want {
		if err != nil || !strings.Contains(string(data), `"leftover_dragon":true`) {
			t.Fatalf("state = %s, %v; want the dragon kept on file", data, err)
		}
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state = %s, %v; want no file", data, err)
	}
}

func TestDragonCleanupThatMissesIsReportedAndKeptOnFile(t *testing.T) {
	d, f, recs, err := outlasted(t, 1, never)
	if !errors.Is(err, ErrDragonLeft) || len(recs) != 1 || recs[0].Outcome != BossTimeout {
		t.Fatalf("Run = %+v, %v; want the timeout and a dragon left", recs, err)
	}
	if n := f.Count("kill @e[type=ender_dragon]"); n != 2 {
		t.Errorf("%d kills, want one before and one after loading the End again", n)
	}
	assertLeftover(t, d.StateFile, true)
}

func TestDragonCleanupLoadsTheEndAgainToReachItsDragon(t *testing.T) {
	// The dragon is back in reach once the areas have been added a second time.
	d, _, _, err := outlasted(t, 1, func(f *FakeConsole) bool { return f.Count("0 -1 crew-dragon-0") > 1 })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertLeftover(t, d.StateFile, false)
}

func TestDragonStopsTheSeriesWhenTheKillBetweenRunsMisses(t *testing.T) {
	d, f, recs, err := outlasted(t, 3, never)
	if !errors.Is(err, ErrDragonLeft) || len(recs) != 1 {
		t.Fatalf("Run = %d records, %v; want the series stopped after one", len(recs), err)
	}
	// Twice between the runs, and not again on the way out.
	if n := f.Count("kill @e[type=ender_dragon]"); n != 2 {
		t.Errorf("%d kills, want 2", n)
	}
	assertLeftover(t, d.StateFile, true)
}

// The scoreboard alone is enough: no state file knows of this dragon.
func TestDragonDoesNotStartWhileAMarkedDragonIsOutOfReach(t *testing.T) {
	s := newEndSim()
	s.dragons, s.marked = 1, true
	s.outOfReach = func() bool { return true }
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Tasks = s
	recs, err := d.Run(context.Background())
	if !errors.Is(err, ErrDragonLeft) || len(recs) != 0 || !strings.Contains(err.Error(), "scoreboard objectives remove crew_dragon`") || !strings.Contains(err.Error(), "scoreboard objectives remove crew_dragon_run") {
		t.Fatalf("Run = %+v, %v; want a refusal that says how to clear it", recs, err)
	}
	for _, hint := range []string{"in the End", "tickingarea add", "testfor @e[type=ender_dragon]", "tickingarea remove find"} {
		if !strings.Contains(err.Error(), hint) {
			t.Errorf("the refusal does not mention %q: %v", hint, err)
		}
	}
	// One kill and one more with the End loaded again, and none on the way out.
	if n := f.Count("kill @e[type=ender_dragon]"); n != 2 {
		t.Errorf("%d kills, want 2", n)
	}
	if f.Count("testfor @e[type=ender_dragon]") != 0 || len(s.placed) != 0 {
		t.Errorf("a refused run went on to the fight:\n%s", strings.Join(f.Cmds, "\n"))
	}
	assertHome(t, s)
}

func TestDragonClearsAMarkedDragonBeforeItStarts(t *testing.T) {
	s := newEndSim()
	s.dragons, s.marked = 1, true
	f := &FakeConsole{Respond: s.Exec}
	d := newDragonTest(f)
	d.Tasks = s
	recs, err := d.Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Dragon != DragonRespawned {
		t.Fatalf("Run = %+v, %v; want a fight against a new dragon", recs, err)
	}
}

func TestDragonWaitsForAKilledDragonToLeaveTheScoreboard(t *testing.T) {
	s := newEndSim()
	s.natural, s.aliveFor, s.lingers = 1, 1000, 5
	d := newDragonTest(&FakeConsole{Respond: s.Exec})
	d.StateFile = filepath.Join(t.TempDir(), "homes.json")
	if _, err := d.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertLeftover(t, d.StateFile, false)
}

// A scoreboard that cannot be read, or a mark that did not take, is no
// ground to fight on.
func TestDragonFightsNothingItCannotKeepTrackOf(t *testing.T) {
	for name, reply := range map[string]string{
		"an unreadable reply":   "Syntax error",
		"a mark that is absent": "There are no tracked players on the scoreboard",
	} {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural = 1
			recs, err := newDragonTest(&FakeConsole{Respond: func(cmd string) (string, error) {
				if strings.HasPrefix(cmd, "scoreboard players test ") {
					return reply, nil
				}
				return s.Exec(cmd)
			}}).Run(context.Background())
			if err == nil || len(recs) != 0 {
				t.Fatalf("Run = %+v, %v; want an error and no run", recs, err)
			}
			assertHome(t, s)
		})
	}
}

func TestDragonScoreboardReplies(t *testing.T) {
	for reply, want := range map[string]struct{ marked, counted, readable bool }{
		"Score 1 is in range 1 to 1":                        {true, true, true},
		"No crew_dragon score for director found":           {false, true, true},
		"There are no tracked players on the scoreboard":    {false, true, true},
		"No objective was found by the name 'crew_dragon'":  {false, false, true},
		"Syntax error: Unexpected \"test\"":                 {false, false, false},
		"No objective was found by the name 'some_other_1'": {false, false, false},
	} {
		d := newDragonTest(&FakeConsole{Respond: func(string) (string, error) { return reply, nil }})
		marked, counted, err := d.marked()
		if marked != want.marked || counted != want.counted || (err == nil) != want.readable {
			t.Errorf("%q: marked = %v, %v, %v", reply, marked, counted, err)
		}
	}
}

func TestDragonAddsItsObjectiveBeforeMarking(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	f := &FakeConsole{Respond: s.Exec}
	if _, err := newDragonTest(f).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	add := slices.Index(f.Cmds, "scoreboard objectives add crew_dragon dummy")
	set := slices.Index(f.Cmds, "scoreboard players set @e[type=ender_dragon] crew_dragon 1")
	if add < 0 || set < add {
		t.Errorf("objective added at %d and dragon marked at %d", add, set)
	}
}

// With the dragon also on file, a refusal still does not try the kill again on
// the way out.
func TestDragonRefusalOfAFiledLeftoverKillsOnlyOnce(t *testing.T) {
	d, f, _, _ := outlasted(t, 1, never)
	before := f.Count("kill @e[type=ender_dragon]")
	if _, err := d.Run(context.Background()); !errors.Is(err, ErrDragonLeft) {
		t.Fatalf("Run = %v, want a refusal", err)
	}
	if n := f.Count("kill @e[type=ender_dragon]") - before; n != 2 {
		t.Errorf("%d kills in the refused run, want 2", n)
	}
	assertLeftover(t, d.StateFile, true)
}

// kills is an observer that only counts what was killed.
type kills struct{ n int }

func (k *kills) FightStart(time.Time) {}
func (k *kills) WarriorDied(string)   {}
func (k *kills) MobsKilled(n int)     { k.n += n }

func TestDragonTellsTheObserverOfAProvenKillOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		vanish bool
		want   int
	}{"killed": {false, 1}, "out of sight": {true, 0}} {
		t.Run(name, func(t *testing.T) {
			s := newEndSim()
			s.natural, s.vanish = 1, tc.vanish
			got := &kills{}
			d := newDragonTest(&FakeConsole{Respond: s.Exec})
			d.Observer = got
			if _, err := d.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got.n != tc.want {
				t.Errorf("observer told of %d kills, want %d", got.n, tc.want)
			}
		})
	}
}

func TestDragonRecordsAScoreboardThatStopsAnsweringAsAborted(t *testing.T) {
	s := newEndSim()
	s.natural = 1
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if s.fighting && s.dragons == 0 && strings.HasPrefix(cmd, "scoreboard players test ") {
			return "", errors.New("console gone")
		}
		return s.Exec(cmd)
	}}
	recs, err := newDragonTest(f).Run(context.Background())
	if err == nil || len(recs) != 1 || recs[0].Outcome != BossFailed {
		t.Fatalf("Run = %+v, %v; want one aborted run", recs, err)
	}
}

// A fatally hit dragon is still found for some seconds.
func TestDragonOutwaitsADyingDragonAfterAWipe(t *testing.T) {
	s := newEndSim()
	s.natural, s.aliveFor = 1, 1000
	for _, n := range []string{"Rusty", "Slate", "Tinder"} {
		s.dieAt[n] = []int{2}
	}
	var d *DragonTest
	var hit time.Time
	d = newDragonTest(&FakeConsole{Respond: func(cmd string) (string, error) {
		if s.fighting && strings.HasPrefix(cmd, "testfor ") {
			if s.counts == 1 {
				hit = d.Now()
			} else if s.counts >= 2 && d.Now().Sub(hit) >= 5*time.Second {
				s.dragons = 0
			}
		}
		return s.Exec(cmd)
	}})
	recs, err := d.Run(context.Background())
	if err != nil || len(recs) != 1 || recs[0].Outcome != BossKilled {
		t.Fatalf("Run = %+v, %v; want the kill", recs, err)
	}
}

// spreadplayers moves whoever it names, so it has to leave a draining unit
// where it is like every other command aimed at a warrior.
func TestTheDragonTestSpreadsOnlyUnitsThatAreNotDraining(t *testing.T) {
	s := newEndSim()
	f := &FakeConsole{Respond: s.Exec}
	if _, err := newDragonTest(f).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	spread := 0
	for _, cmd := range f.Cmds {
		if !strings.Contains(cmd, "spreadplayers") {
			continue
		}
		spread++
		if !strings.Contains(cmd, "tag=!"+drainingTag) {
			t.Errorf("spread a unit without asking whether it is draining: %s", cmd)
		}
	}
	if spread == 0 {
		t.Error("nobody was spread")
	}
}
