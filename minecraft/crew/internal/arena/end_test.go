package arena

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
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
	// dieAt kills a warrior on the dragon count of that number.
	dieAt    map[string][]int
	stuck    bool
	onSummon func()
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
		s.dragons = 0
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
		}
		if s.dragons == 0 {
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
	if want := `Rusty {"template":"place_crystal","block":{"x":3,"y":64,"z":0}}`; s.placed[0] != want {
		t.Errorf("first placement = %s, want %s", s.placed[0], want)
	}
	if f.Count("fill -3 65 -3 3 65 3 air replace fire") != 2 || f.Count(`effect "Rusty" resistance 0`) != 2 {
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
	s.aliveFor = 6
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
	if f.Count("kill @e[type=ender_dragon]") != 1 || s.summoned != 2 {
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
