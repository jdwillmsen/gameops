package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

var hubPos = TargetPosition{X: 0, Y: 64, Z: -400}

// duelSim answers the console for a duel. A duelist goes down a scripted time
// after the start signal of its round; with respawn set (the default) it
// reappears at the world spawn, and without it the unit reads as missing.
type duelSim struct {
	clock   *fakeClock
	round   int
	armed   bool
	goAt    time.Time
	dieAt   map[int]map[string]time.Duration
	respawn bool
	// humanAfter makes a non-crew player show up that long after a start.
	humanAfter time.Duration
	list       string
}

func newDuelSim(clock *fakeClock) *duelSim {
	return &duelSim{
		clock: clock,
		// A real death shows as a respawn at the world spawn; a unit that
		// reads as missing has left the world.
		respawn: true,
		dieAt:   map[int]map[string]time.Duration{},
		list:    "There are 4/10 players online:\nRusty, Slate, Tinder, Agate",
	}
}

func (s *duelSim) die(round int, name string, after time.Duration) {
	if s.dieAt[round] == nil {
		s.dieAt[round] = map[string]time.Duration{}
	}
	s.dieAt[round][name] = after
}

func (s *duelSim) down(name string) bool {
	after, ok := s.dieAt[s.round][name]
	return s.armed && ok && s.clock.Now().Sub(s.goAt) >= after
}

func (s *duelSim) Exec(cmd string) (string, error) {
	switch {
	case cmd == "list":
		if s.humanAfter > 0 && s.armed && s.clock.Now().Sub(s.goAt) >= s.humanAfter {
			return "There are 5/10 players online:\nRusty, Slate, Tinder, Agate, Steve99", nil
		}
		return s.list, nil
	case strings.HasPrefix(cmd, "testfor @e[name="):
		n := warriorName(cmd)
		if s.down(n) && !s.respawn {
			return "ERROR: No targets matched selector", nil
		}
		return "Found " + n, nil
	case strings.HasPrefix(cmd, "querytarget @a[name="):
		if s.down(queryName(cmd)) && s.respawn {
			return targetJSON(hubPos), nil
		}
		return targetJSON(TargetPosition{X: 0, Y: 65, Z: -760}), nil
	}
	return "", nil
}

// hooks wires the sim to a policy: Go starts a round's clock, Disarm ends it.
func (s *duelSim) hooks(p *FakePolicy) {
	p.OnGo = func() { s.round++; s.armed = true; s.goAt = s.clock.Now() }
	p.OnDisarm = func() { s.armed = false }
}

type duelRig struct {
	d      *Duel
	f      *FakeConsole
	s      *duelSim
	policy *FakePolicy
	sink   *FakeSink
	clock  *fakeClock
	out    *strings.Builder
}

func newDuelRig() *duelRig {
	clock := newFakeClock()
	s := newDuelSim(clock)
	f := &FakeConsole{Respond: s.Exec}
	policy, sink := &FakePolicy{}, &FakeSink{}
	s.hooks(policy)
	out := &strings.Builder{}
	return &duelRig{
		f: f, s: s, policy: policy, sink: sink, clock: clock, out: out,
		d: &Duel{
			Console: f, Layout: bossLayout(),
			Red: []string{"Rusty", "Slate"}, Blue: []string{"Tinder", "Agate"},
			RedProfile: "alpha", BlueProfile: "beta",
			Kits:   []string{"vanguard/t5", "ranger/t5"},
			Rounds: 2, RoundTimeout: time.Minute, MaxWall: 30 * time.Minute,
			CrewNames: DefaultCrewNames, Duelists: []string{"Rusty", "Slate", "Tinder", "Agate"},
			Policy: policy, Sink: sink, RunID: "run-1",
			Spacing: 12, Poll: 5 * time.Second, Settle: 25 * time.Second,
			KitGap: 3 * time.Second, Countdown: 5 * time.Second,
			Out: out, Now: clock.Now, Sleep: clock.Sleep,
		},
	}
}

func (r *duelRig) run(t *testing.T) []DuelRound {
	t.Helper()
	rounds, err := r.d.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, r.out.String())
	}
	return rounds
}

func countPrefix(cmds []string, prefix string) int {
	n := 0
	for _, c := range cmds {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestDuelSwapsSidesAndScoresEachSide(t *testing.T) {
	r := newDuelRig()
	r.s.die(1, "Tinder", 20*time.Second)
	r.s.die(1, "Agate", 30*time.Second)
	r.s.die(2, "Rusty", 15*time.Second)
	r.s.die(2, "Slate", 25*time.Second)
	rounds := r.run(t)

	if len(rounds) != 2 {
		t.Fatalf("rounds = %+v", rounds)
	}
	if rounds[0].Winner != SideRed || rounds[0].WinnerTeam != "red" || rounds[1].Winner != SideRed || rounds[1].WinnerTeam != "blue" {
		t.Errorf("winners = %+v, want the red spawn twice, red then blue as teams", rounds)
	}
	if !reflect.DeepEqual(rounds[1].RedSpawn, []string{"Tinder", "Agate"}) {
		t.Errorf("round 2 red spawn = %v, want the sides swapped", rounds[1].RedSpawn)
	}
	if len(r.sink.Cards) != 4 {
		t.Fatalf("cards = %d, want one per side per round", len(r.sink.Cards))
	}
	c := r.sink.Cards[0]
	if c.Rules != tactics.RulesHeldMobs {
		t.Errorf("duel card rules = %d", c.Rules)
	}
	if c.Side != SideRed || c.Profile != "alpha" || c.Opponent != "beta" || c.Outcome != tactics.OutcomeWin ||
		c.Kills != 2 || c.Scenario != tactics.ScenarioDuel || c.Family != tactics.FamilyPlayer || c.RunID != "run-1" {
		t.Errorf("red card = %+v", c)
	}
	if !reflect.DeepEqual(c.Deaths, map[string]int{"Rusty": 0, "Slate": 0}) {
		t.Errorf("red deaths = %v", c.Deaths)
	}
	b := r.sink.Cards[1]
	if b.Side != SideBlue || b.Profile != "beta" || b.Outcome != tactics.OutcomeLoss || b.Kills != 0 || b.TotalDeaths() != 2 {
		t.Errorf("blue card = %+v", b)
	}
	if b.Seconds < 30 {
		t.Errorf("blue seconds = %v, want the round to last until the last death", b.Seconds)
	}
	swapped := r.sink.Cards[2]
	if swapped.Side != SideRed || swapped.Profile != "beta" || swapped.Outcome != tactics.OutcomeWin {
		t.Errorf("round 2 red-spawn card = %+v, want beta on the red spawn", swapped)
	}
	if got := r.sink.Cards[2].Score(); got <= r.sink.Cards[3].Score() {
		t.Errorf("winner scores %v, loser %v", got, r.sink.Cards[3].Score())
	}
}

func TestDuelMirrorsSpawnPointsAndSwapsThem(t *testing.T) {
	r := newDuelRig()
	r.run(t)
	for _, want := range []string{
		`tp @a[name="Rusty",tag=!crew_draining] 0 65 -772 0 0`, `tp @a[name="Tinder",tag=!crew_draining] 0 65 -748 180 0`,
		`tp @a[name="Slate",tag=!crew_draining] 3 65 -772 0 0`, `tp @a[name="Agate",tag=!crew_draining] -3 65 -748 180 0`,
		// Round 2: the teams stand on each other's lines.
		`tp @a[name="Tinder",tag=!crew_draining] 0 65 -772 0 0`, `tp @a[name="Rusty",tag=!crew_draining] 0 65 -748 180 0`,
	} {
		if !hasCommand(r.f.Cmds, want) {
			t.Errorf("missing %q in\n%s", want, strings.Join(r.f.Cmds, "\n"))
		}
	}
	red, blue := r.d.spawnPoint(SideRed, 3), r.d.spawnPoint(SideBlue, 3)
	c := r.d.Layout.Center
	if red.X-c.X != c.X-blue.X || red.Z-c.Z != c.Z-blue.Z || red.Y != blue.Y {
		t.Errorf("red %+v and blue %+v are not mirrored about %+v", red, blue, c)
	}
}

func TestDuelGivesBothSidesTheSameKitBySlot(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.run(t)
	var kits []string
	for _, c := range r.f.Cmds {
		if strings.Contains(c, "function kits/") {
			kits = append(kits, c)
		}
	}
	want := []string{
		`execute as @a[name="Rusty",tag=!crew_draining] at @s run function kits/vanguard/t5`,
		`execute as @a[name="Tinder",tag=!crew_draining] at @s run function kits/vanguard/t5`,
		`execute as @a[name="Slate",tag=!crew_draining] at @s run function kits/ranger/t5`,
		`execute as @a[name="Agate",tag=!crew_draining] at @s run function kits/ranger/t5`,
	}
	if !reflect.DeepEqual(kits, want) {
		t.Errorf("kit commands = %v, want %v", kits, want)
	}
	if !before(r.f.Cmds, `clear @a[name="Agate",tag=!crew_draining]`, want[0]) {
		t.Error("a kit was handed out before every inventory was cleared")
	}
}

func TestDuelHoldsTheUnitKitPackOffWhileKitting(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.run(t)
	// The duelist kit on Rusty, the vanguard, is the case the pack would strip.
	hold := `scoreboard players set @a[name="Rusty"] kitwait 30`
	release := `scoreboard players set @a[name="Rusty"] kitwait 0`
	if !before(r.f.Cmds, hold, `clear @a[name="Rusty",tag=!crew_draining]`) || !before(r.f.Cmds, `@a[name="Agate",tag=!crew_draining] at @s run function`, release) {
		t.Errorf("commands:\n%s", strings.Join(r.f.Cmds, "\n"))
	}
	// Nothing releases it while the round is still being polled.
	last := 0
	for i, c := range r.f.Cmds {
		if strings.HasPrefix(c, `testfor @a[name="Rusty"`) {
			last = i
		}
	}
	if first := slices.Index(r.f.Cmds, release); first < last {
		t.Errorf("released at command %d, before the last poll at %d", first, last)
	}
}

func TestDuelKitFollowsTheSlotAcrossTheSwap(t *testing.T) {
	r := newDuelRig()
	r.run(t)
	if n := r.f.Count(`@a[name="Tinder",tag=!crew_draining] at @s run function kits/vanguard/t5`); n != 2 {
		t.Errorf("Tinder got its vanguard kit %d times in 2 rounds", n)
	}
}

func TestDuelRefusesRollingKitsAndMismatchedKitLists(t *testing.T) {
	for _, kits := range [][]string{{"vanguard/roll", "ranger/t5"}, {"vanguard/elite", "ranger/t5"}, {"vanguard/t5"}, {"random", "random"}} {
		r := newDuelRig()
		r.d.Kits = kits
		if _, err := r.d.Run(context.Background()); err == nil {
			t.Errorf("kits %v accepted", kits)
		}
		if len(r.f.Cmds) != 0 {
			t.Errorf("kits %v touched the server before failing: %v", kits, r.f.Cmds)
		}
	}
}

func TestDuelWithoutKitsLeavesInventoriesAlone(t *testing.T) {
	r := newDuelRig()
	r.d.Kits = nil
	r.d.Rounds = 1
	r.run(t)
	if countPrefix(r.f.Cmds, "clear ") != 0 || r.f.Count("function kits/") != 0 {
		t.Errorf("a kit-less duel cleared or kitted:\n%s", strings.Join(r.f.Cmds, "\n"))
	}
}

func TestDuelTargetPolicyOrder(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.s.die(1, "Tinder", 10*time.Second)
	r.s.die(1, "Agate", 20*time.Second)
	r.run(t)
	want := []string{"arm", "go", "out:Tinder", "out:Agate", "disarm"}
	if !reflect.DeepEqual(r.policy.Calls, want) {
		t.Errorf("policy calls = %v, want %v", r.policy.Calls, want)
	}
	if !reflect.DeepEqual(r.policy.Roster, Roster{Red: []string{"Rusty", "Slate"}, Blue: []string{"Tinder", "Agate"}}) {
		t.Errorf("roster = %+v", r.policy.Roster)
	}
}

func TestDuelStartSignalFollowsPlacementAndKits(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	var cmdsAtGo int
	prev := r.policy.OnGo
	r.policy.OnGo = func() { cmdsAtGo = len(r.f.Cmds); prev() }
	r.s.die(1, "Tinder", 10*time.Second)
	r.s.die(1, "Agate", 20*time.Second)
	r.run(t)
	for i, c := range r.f.Cmds {
		if i >= cmdsAtGo && (strings.HasPrefix(c, "tp ") || strings.Contains(c, "function kits/")) {
			t.Errorf("%q ran after the start signal", c)
		}
	}
}

func TestDuelTimeoutScoresBothSidesAsTimeouts(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	rounds := r.run(t)
	if rounds[0].Outcome != DuelTimeout || rounds[0].Winner != "" || rounds[0].Seconds < 60 {
		t.Errorf("round = %+v", rounds[0])
	}
	for _, c := range r.sink.Cards {
		if c.Outcome != tactics.OutcomeTimeout || c.Kills != 0 {
			t.Errorf("card = %+v", c)
		}
	}
}

func TestDuelMutualWipeIsADraw(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	for _, n := range []string{"Rusty", "Slate", "Tinder", "Agate"} {
		r.s.die(1, n, 20*time.Second)
	}
	rounds := r.run(t)
	if rounds[0].Outcome != DuelDraw || rounds[0].Winner != "" {
		t.Errorf("round = %+v", rounds[0])
	}
	if c := r.sink.Cards[0]; c.Outcome != tactics.OutcomeTimeout || c.Kills != 2 || c.TotalDeaths() != 2 {
		t.Errorf("draw card = %+v", c)
	}
}

func TestDuelAShortGapIsNotADeath(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	var tinderPolls int
	f := r.f
	prev := f.Respond
	f.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[name=\"Tinder\"") {
			tinderPolls++
			if tinderPolls >= 5 && tinderPolls <= 6 {
				return "ERROR: No targets matched selector", nil
			}
		}
		return prev(cmd)
	}
	rounds := r.run(t)
	if rounds[0].Outcome != DuelTimeout || r.sink.Cards[1].TotalDeaths() != 0 {
		t.Errorf("a two-poll gap counted as a death: %+v %+v", rounds[0], r.sink.Cards[1])
	}
}

func TestDuelMissingDuelistAbortsTheRoundInsteadOfScoringALoss(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.s.respawn = false
	r.s.die(1, "Tinder", 10*time.Second)
	rounds, err := r.d.Run(context.Background())
	if !errors.Is(err, ErrDuelistGone) || !strings.Contains(err.Error(), "Tinder") {
		t.Fatalf("err = %v, want ErrDuelistGone naming the unit", err)
	}
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted || rounds[0].Winner != "" {
		t.Fatalf("rounds = %+v, want one aborted round", rounds)
	}
	if len(r.sink.Cards) != 2 {
		t.Fatalf("cards = %d, want one per side", len(r.sink.Cards))
	}
	for _, c := range r.sink.Cards {
		if c.Outcome != tactics.OutcomeAborted || c.TotalDeaths() != 0 {
			t.Errorf("card = %+v, want aborted with no death on it", c)
		}
	}
	if slices.Contains(r.policy.Out, "Tinder") {
		t.Error("the vanished duelist was reported as eliminated")
	}
}

func TestDuelOnlyAllowListedUnitsMayDuelWhateverIsOnline(t *testing.T) {
	r := newDuelRig()
	r.d.Duelists = []string{"Rusty", "Slate", "Tinder"}
	if _, err := r.d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Agate") {
		t.Fatalf("err = %v, want Agate refused: crew may be online without being fair game", err)
	}
	if r.f.Count("tp ") != 0 || r.f.Count("clear ") != 0 {
		t.Error("the server was touched before the refusal")
	}
}

func TestDuelARespawnedDuelistStaysOut(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.s.respawn = true
	r.s.die(1, "Tinder", 10*time.Second)
	r.s.die(1, "Agate", 20*time.Second)
	rounds := r.run(t)
	if rounds[0].Outcome != DuelDecided || rounds[0].Winner != SideRed {
		t.Errorf("round = %+v, want red to win though the blue units stand at spawn again", rounds[0])
	}
}

func TestDuelRefusesWhenAHumanIsOnline(t *testing.T) {
	r := newDuelRig()
	r.s.list = "There are 5/10 players online:\nRusty, Slate, Tinder, Agate, Steve99"
	_, err := r.d.Run(context.Background())
	var busy *NotAloneError
	if !errors.As(err, &busy) || !slices.Equal(busy.Names, []string{"Steve99"}) {
		t.Fatalf("err = %v, want a refusal naming Steve99", err)
	}
	if r.f.Count("tp ") != 0 || r.f.Count("tickingarea") != 0 || len(r.policy.Calls) != 0 || len(r.sink.Cards) != 0 {
		t.Errorf("a refused duel touched the server: %v", r.f.Cmds)
	}
}

func TestDuelRunsWithAListedHuman(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.s.list = "There are 5/10 players online:\nRusty, Slate, Tinder, Agate, Steve99"
	r.d.CrewNames = append(slices.Clone(DefaultCrewNames), "Steve99")
	r.run(t)
}

func TestDuelAbortsWhenAHumanJoinsMidRound(t *testing.T) {
	r := newDuelRig()
	r.s.humanAfter = 20 * time.Second
	rounds, err := r.d.Run(context.Background())
	var busy *NotAloneError
	if !errors.As(err, &busy) {
		t.Fatalf("err = %v, want NotAloneError", err)
	}
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted {
		t.Fatalf("rounds = %+v", rounds)
	}
	for _, c := range r.sink.Cards {
		if c.Outcome != tactics.OutcomeAborted {
			t.Errorf("card = %+v, want aborted", c)
		}
	}
	if last := r.policy.Calls[len(r.policy.Calls)-1]; last != "disarm" {
		t.Errorf("policy calls = %v, want a disarm last", r.policy.Calls)
	}
	if r.f.Count("tickingarea remove") == 0 {
		t.Error("ticking areas left loaded")
	}
}

func TestDuelKillSwitchStopsTheRun(t *testing.T) {
	r := newDuelRig()
	r.d.Halted = func() bool { return r.s.armed && r.clock.Now().Sub(r.s.goAt) >= 10*time.Second }
	rounds, err := r.d.Run(context.Background())
	if !errors.Is(err, ErrDuelHalted) {
		t.Fatalf("err = %v", err)
	}
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted || r.policy.Calls[len(r.policy.Calls)-1] != "disarm" {
		t.Errorf("rounds %+v, calls %v", rounds, r.policy.Calls)
	}
}

func TestDuelWallClockCapEndsTheRun(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 10
	r.d.MaxWall = 100 * time.Second
	rounds, err := r.d.Run(context.Background())
	if !errors.Is(err, ErrDuelWallClock) {
		t.Fatalf("err = %v, want the wall-clock cap", err)
	}
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted {
		t.Errorf("rounds = %+v", rounds)
	}
}

func TestDuelWallClockCapStopsBetweenRounds(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 10
	for round := 1; round <= 10; round++ {
		r.s.die(round, "Tinder", 5*time.Second)
		r.s.die(round, "Agate", 5*time.Second)
		r.s.die(round, "Rusty", 5*time.Second)
		r.s.die(round, "Slate", 5*time.Second)
	}
	r.d.MaxWall = 90 * time.Second
	rounds, err := r.d.Run(context.Background())
	if !errors.Is(err, ErrDuelWallClock) || len(rounds) == 0 || len(rounds) >= 10 {
		t.Errorf("%d rounds, err %v: want the cap to cut a long run short", len(rounds), err)
	}
}

func TestDuelInterruptEndsTheRoundAndCleansUp(t *testing.T) {
	r := newDuelRig()
	ctx, cancel := context.WithCancel(context.Background())
	r.d.Sleep = func(d time.Duration) {
		r.clock.Sleep(d)
		if r.s.armed && r.clock.Now().Sub(r.s.goAt) >= 10*time.Second {
			cancel()
		}
	}
	rounds, err := r.d.Run(ctx)
	if !errors.Is(err, context.Canceled) || len(rounds) != 1 || rounds[0].Outcome != DuelAborted {
		t.Fatalf("rounds %+v, err %v", rounds, err)
	}
	if r.policy.Calls[len(r.policy.Calls)-1] != "disarm" || r.f.Count("tickingarea remove") == 0 {
		t.Error("an interrupt left the duel armed or the areas loaded")
	}
	if r.f.Count(`@a[name="Rusty"] kitwait 0`) != 1 {
		t.Error("an interrupt left the unit-kit pack held off")
	}
}

// A real console is a kubectl exec and a log read, so every command costs time,
// and no gap between holds may reach what one hold lasts.
func TestDuelKitPackHoldNeverLapsesOnASlowConsole(t *testing.T) {
	for _, delay := range []time.Duration{500 * time.Millisecond, 3 * time.Second} {
		r := newDuelRig()
		r.d.Rounds, r.d.RoundTimeout = 1, 3*time.Minute
		sim := r.f.Respond
		last := map[string]time.Time{}
		var worst time.Duration
		r.f.Respond = func(cmd string) (string, error) {
			r.clock.Sleep(delay)
			if name, ok := strings.CutPrefix(cmd, `scoreboard players set @a[name="`); ok {
				name, steps, _ := strings.Cut(name, `"] kitwait `)
				if before, held := last[name]; held {
					worst = max(worst, r.clock.Now().Sub(before))
				}
				if last[name] = r.clock.Now(); steps == "0" {
					delete(last, name)
				}
			}
			return sim(cmd)
		}
		rounds := r.run(t)
		if worst >= kitHoldLasts {
			t.Errorf("%s a command: %s between holds, which lasts %s", delay, worst, kitHoldLasts)
		}
		if rounds[0].KitHoldLapsed {
			t.Errorf("%s a command: the round is marked as lapsed", delay)
		}
	}
}

func TestDuelRetriesAFailedHoldAtOnce(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	sim, failed := r.f.Respond, false
	r.f.Respond = func(cmd string) (string, error) {
		if strings.HasSuffix(cmd, `"Rusty"] kitwait 30`) && !failed {
			failed = true
			return "", errors.New("exec failed")
		}
		return sim(cmd)
	}
	rounds := r.run(t)
	i := slices.Index(r.f.Cmds, `scoreboard players set @a[name="Rusty"] kitwait 30`)
	if r.f.Cmds[i+1] != r.f.Cmds[i] || rounds[0].KitHoldLapsed {
		t.Errorf("after a failed hold came %q, lapsed %v", r.f.Cmds[i+1], rounds[0].KitHoldLapsed)
	}
}

func TestDuelMarksARoundWhoseHoldLapsed(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds, r.d.RoundTimeout = 1, 2*time.Minute
	sim := r.f.Respond
	r.f.Respond = func(cmd string) (string, error) {
		if r.s.armed && strings.HasSuffix(cmd, "kitwait 30") {
			return "", errors.New("exec failed")
		}
		return sim(cmd)
	}
	if rounds := r.run(t); !rounds[0].KitHoldLapsed {
		t.Errorf("round = %+v, want it marked", rounds[0])
	}
}

func TestDuelMarksARoundKittedWithoutAHold(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	sim, failures := r.f.Respond, 0
	r.f.Respond = func(cmd string) (string, error) {
		if strings.HasSuffix(cmd, `"Rusty"] kitwait 30`) && failures < 2 {
			failures++
			return "", errors.New("exec failed")
		}
		return sim(cmd)
	}
	rounds := r.run(t)
	if !rounds[0].KitHoldLapsed || !r.sink.Cards[0].KitHoldLapsed {
		t.Errorf("round %+v, card %+v: want both marked", rounds[0], r.sink.Cards[0])
	}
}

func TestDuelLimitsHowOftenAFailingHoldIsTried(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds, r.d.RoundTimeout = 1, 2*time.Minute
	sim, tries := r.f.Respond, 0
	r.f.Respond = func(cmd string) (string, error) {
		if strings.HasSuffix(cmd, `"Rusty"] kitwait 30`) {
			tries++
			return "", errors.New("exec failed")
		}
		return sim(cmd)
	}
	r.run(t)
	// Two tries at most once in 5 s, over a round of little more than 2 min.
	if tries > 70 {
		t.Errorf("a failing hold was tried %d times", tries)
	}
}

func TestPolicyTagCommandsCheckTheHoldsAge(t *testing.T) {
	f, clock := &FakeConsole{}, newFakeClock()
	hold := &kitHold{Console: f, logf: func(string, ...any) {}, now: clock.Now}
	hold.start([]string{"Rusty"})
	policy := &ConsolePolicy{Console: f}
	restore := hold.watch(&SquadPolicy{Tags: policy})
	clock.Sleep(kitHoldRenew)
	if err := policy.Arm(Roster{Red: []string{"Rusty"}}); err != nil {
		t.Fatal(err)
	}
	if n := f.Count("kitwait 30"); n != 2 {
		t.Errorf("hold set %d times, want it renewed by the first tag command", n)
	}
	restore()
	if policy.Console != Console(f) {
		t.Error("the policy's console was not put back")
	}
}

func TestDuelFailedArmMeasuresNothing(t *testing.T) {
	r := newDuelRig()
	r.policy.ArmErr = errors.New("no engine")
	rounds, err := r.d.Run(context.Background())
	if err == nil || len(rounds) != 0 || len(r.sink.Cards) != 0 {
		t.Fatalf("rounds %+v, cards %d, err %v", rounds, len(r.sink.Cards), err)
	}
	if !reflect.DeepEqual(r.policy.Calls, []string{"arm", "disarm"}) {
		t.Errorf("policy calls = %v, want no start signal", r.policy.Calls)
	}
	// A refused arming is how a duelist that left its squad to drain shows,
	// so nothing may have been taken from anyone by then.
	if r.f.Count("function kits/") != 0 || r.f.Count("clear @a") != 0 {
		t.Errorf("kits touched before the duel armed: %v", r.f.Cmds)
	}
}

func TestDuelMissingDuelistFailsBeforeTouchingAnyone(t *testing.T) {
	r := newDuelRig()
	prev := r.f.Respond
	r.f.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, `testfor @e[name="Agate"`) {
			return "ERROR: No targets matched selector", nil
		}
		return prev(cmd)
	}
	if _, err := r.d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Agate") {
		t.Fatalf("err = %v", err)
	}
	if countPrefix(r.f.Cmds, "tp ") != 0 || countPrefix(r.f.Cmds, "clear ") != 0 {
		t.Error("a duelist was moved or cleared though another was missing")
	}
}

func TestDuelSinkFailureIsReported(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.sink.Err = errors.New("disk full")
	r.s.die(1, "Tinder", 10*time.Second)
	r.s.die(1, "Agate", 10*time.Second)
	if _, err := r.d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v", err)
	}
}

func TestDuelValidation(t *testing.T) {
	cases := map[string]func(*Duel){
		"no rounds":         func(d *Duel) { d.Rounds = 0 },
		"too many rounds":   func(d *Duel) { d.Rounds = MaxDuelRounds + 1 },
		"timeout too short": func(d *Duel) { d.RoundTimeout = time.Second },
		"timeout too long":  func(d *Duel) { d.RoundTimeout = time.Hour },
		"no wall cap":       func(d *Duel) { d.MaxWall = 0 },
		"wall cap too long": func(d *Duel) { d.MaxWall = 3 * time.Hour },
		"unequal sides":     func(d *Duel) { d.Blue = d.Blue[:1]; d.Kits = nil },
		"empty sides":       func(d *Duel) { d.Red, d.Blue, d.Kits = nil, nil, nil },
		"six a side": func(d *Duel) {
			d.Red = []string{"Agate", "Basalt", "Cobble", "Dusty", "Ember", "Flint"}
			d.Blue = []string{"Gravel", "Hazel", "Ingot", "Jasper", "Kettle", "Loam"}
			d.Kits = nil
		},
		"a name twice":      func(d *Duel) { d.Blue = []string{"Rusty", "Agate"} },
		"not a crew unit":   func(d *Duel) { d.Blue = []string{"Steve99", "Agate"} },
		"crew, not allowed": func(d *Duel) { d.Blue = []string{"Basalt", "Agate"} },
		"no allow list":     func(d *Duel) { d.Duelists = nil },
		"a quote in name":   func(d *Duel) { d.Duelists = append(d.Duelists, `a"b`); d.Blue = []string{`a"b`, "Agate"} },
		"no policy":         func(d *Duel) { d.Policy = nil },
		"no sink":           func(d *Duel) { d.Sink = nil },
		"no console":        func(d *Duel) { d.Console = nil },
		"spacing too thin":  func(d *Duel) { d.Spacing = 2 },
		"spacing too wide":  func(d *Duel) { d.Spacing = 60 },
		"no floor":          func(d *Duel) { d.Layout.FloorRadius = 0 },
	}
	for name, mutate := range cases {
		r := newDuelRig()
		mutate(r.d)
		if _, err := r.d.Run(context.Background()); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if r.f.Count("tp ") != 0 {
			t.Errorf("%s: touched the server", name)
		}
	}
}

func TestValidateLabTarget(t *testing.T) {
	for _, ok := range []string{"lab", "crew-lab", "k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0"} {
		if err := ValidateLabTarget(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "fwb", "FWB", "minecraft-fwb", "k8s:jdwillmsen-prd/minecraft-fwb-prd-bedrock-0",
		"k8s:fwb/crew-lab", "k8s:jdwillmsen-prd/some-other-pod", "k8s:ns", "k8s:/pod", "Lab Name", "lab;rm",
	} {
		if err := ValidateLabTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRosterEnemy(t *testing.T) {
	r := Roster{Red: []string{"A", "B"}, Blue: []string{"C"}}
	for _, c := range []struct {
		self, other string
		want        bool
	}{
		{"A", "C", true}, {"C", "B", true},
		{"A", "B", false}, {"A", "A", false},
		{"A", "Steve", false}, {"Steve", "A", false}, {"Dusty", "C", false},
	} {
		if got := r.Enemy(c.self, c.other); got != c.want {
			t.Errorf("Enemy(%s,%s) = %v, want %v", c.self, c.other, got, c.want)
		}
	}
}

func TestConsolePolicyTagsAndClears(t *testing.T) {
	f := &FakeConsole{}
	p := &ConsolePolicy{Console: f}
	if err := p.Arm(Roster{Red: []string{"Rusty"}, Blue: []string{"Tinder"}}); err != nil {
		t.Fatal(err)
	}
	if !hasCommand(f.Cmds, `tag "Rusty" add duel_red`) || !hasCommand(f.Cmds, `tag "Tinder" add duel_blue`) {
		t.Errorf("arm commands = %v", f.Cmds)
	}
	if !before(f.Cmds, `tag "Tinder" remove duel_red`, `tag "Rusty" add duel_red`) {
		t.Error("stale tags were not cleared before tagging")
	}
	if err := p.Go(); err != nil || !hasCommand(f.Cmds, `tag "Tinder" add duel_go`) {
		t.Errorf("go: %v %v", err, f.Cmds)
	}
	if err := p.Eliminated("Tinder"); err != nil || !hasCommand(f.Cmds, `tag "Tinder" add duel_out`) {
		t.Errorf("eliminated: %v %v", err, f.Cmds)
	}
	n := len(f.Cmds)
	if err := p.Disarm(); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"duel_red", "duel_blue", "duel_go", "duel_out"} {
		if !hasCommand(f.Cmds[n:], fmt.Sprintf(`tag "Rusty" remove %s`, tag)) {
			t.Errorf("disarm left %s on Rusty", tag)
		}
	}
	n = len(f.Cmds)
	if err := p.Disarm(); err != nil || len(f.Cmds) != n {
		t.Error("a second disarm is not a no-op")
	}
}

func TestConsolePolicyRefusesAnInjectedName(t *testing.T) {
	f := &FakeConsole{}
	p := &ConsolePolicy{Console: f}
	if err := p.Arm(Roster{Red: []string{`x" run kill @a "`}}); err == nil {
		t.Error("a name with a quote was accepted")
	}
	if f.Count("kill") != 0 {
		t.Errorf("injected command reached the console: %v", f.Cmds)
	}
}

func TestJSONLSinkWritesOneCardPerLine(t *testing.T) {
	var buf bytes.Buffer
	s := JSONLSink{W: &buf}
	_ = s.Record(tactics.Scorecard{Side: "red", Outcome: tactics.OutcomeWin})
	_ = s.Record(tactics.Scorecard{Side: "blue", Outcome: tactics.OutcomeLoss})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var c tactics.Scorecard
	if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &c) != nil || c.Side != "blue" {
		t.Errorf("output = %q", buf.String())
	}
}

func TestDuelFitsTheColosseumLayout(t *testing.T) {
	layout, err := LoadLayout("../../lab/colosseum/layout.json")
	if err != nil {
		t.Skipf("no colosseum layout: %v", err)
	}
	r := newDuelRig()
	r.d.Layout = layout
	if err := r.d.validate(); err != nil {
		t.Fatalf("default spacing does not fit the colosseum: %v", err)
	}
	for slot := range r.d.Red {
		for _, p := range []Point{r.d.spawnPoint(SideRed, slot), r.d.spawnPoint(SideBlue, slot)} {
			if p.Y != layout.GroundY+1 {
				t.Errorf("spawn %+v is not on the floor (ground %d)", p, layout.GroundY)
			}
		}
	}
}

func TestValidateComposeFile(t *testing.T) {
	for _, ok := range []string{"minecraft/crew/lab/compose.yaml", "/home/u/worktrees/o/r/feat/x/minecraft/crew/lab/compose.yaml"} {
		if err := ValidateComposeFile(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "fwb/compose.yaml", "/srv/FWB-minecraft/docker-compose.yml", "compose-fwb.yaml"} {
		if err := ValidateComposeFile(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := ValidateLabConsole("crew-lab", "fwb/compose.yaml"); err == nil {
		t.Error("a compose lab on an FWB compose file was accepted")
	}
	if err := ValidateLabConsole("k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0", ""); err != nil {
		t.Errorf("a k8s lab needs no compose file: %v", err)
	}
	if err := ValidateLabConsole("minecraft-fwb", "minecraft/crew/lab/compose.yaml"); err == nil {
		t.Error("an FWB lab was accepted")
	}
}

func TestDuelBeatsOnEveryPollOfARunningRound(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	r.run(t)
	// A minute of 5s polls: the signal is renewed far oftener than the
	// squads let one lapse.
	if r.policy.Beats < 10 {
		t.Errorf("%d beats over a one-minute round of 5s polls", r.policy.Beats)
	}
}

func TestDuelSurvivesALoneMissedBeat(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	// Misses at 3 and 5 are never two in a row.
	r.policy.OnBeat = func(n int) error {
		if n == 3 || n == 5 {
			return errors.New("squad service blinked")
		}
		return nil
	}
	rounds := r.run(t)
	if rounds[0].Outcome != DuelTimeout {
		t.Errorf("round = %+v, want it to run to its timeout", rounds[0])
	}
}

func TestDuelTwoMissedBeatsInARowAbortTheRoundAndDisarm(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 2
	r.policy.OnBeat = func(n int) error {
		if n >= 3 {
			return errors.New("squad service gone")
		}
		return nil
	}
	rounds, err := r.d.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not renewed") {
		t.Fatalf("err = %v, want a heartbeat failure", err)
	}
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted {
		t.Fatalf("rounds = %+v, want the one round aborted", rounds)
	}
	if r.policy.Beats != 4 {
		t.Errorf("%d beats; the round should end on the 2nd miss in a row (beat 4)", r.policy.Beats)
	}
	if last := r.policy.Calls[len(r.policy.Calls)-1]; last != "disarm" {
		t.Errorf("the last policy call was %q, want disarm", last)
	}
	for _, c := range r.sink.Cards {
		if c.Outcome != tactics.OutcomeAborted {
			t.Errorf("card outcome %q; an aborted round must not teach the trainer", c.Outcome)
		}
	}
}

func TestDuelRefusesAPollTooSlowToBeatTheSignal(t *testing.T) {
	r := newDuelRig()
	r.d.Poll = MaxDuelPoll + time.Second
	if _, err := r.d.Run(context.Background()); err == nil || len(r.f.Cmds) != 0 {
		t.Errorf("a %s poll ran (err %v, %d commands)", r.d.Poll, err, len(r.f.Cmds))
	}
	r.d.Poll = MaxDuelPoll
	if err := r.d.validate(); err != nil {
		t.Errorf("the largest allowed poll: %v", err)
	}
}

func TestADrainingUnitIsNotPickedForAMatch(t *testing.T) {
	r := newDuelRig()
	sim := r.f.Respond
	r.f.Respond = func(cmd string) (string, error) {
		if cmd == "testfor @a[tag=crew_draining]" {
			return "Found Bystander, Agate", nil
		}
		return sim(cmd)
	}
	if _, err := r.d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Agate is draining") {
		t.Fatalf("err = %v", err)
	}
	if r.f.Count("clear ") != 0 || r.f.Count("function kits/") != 0 || r.f.Count("tp ") != 0 {
		t.Errorf("a fighter was touched: %v", r.f.Cmds)
	}

	clock := newFakeClock()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "testfor @a[tag=crew_draining]" {
			return "Found Vanguard", nil
		}
		return newSim().Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "zombie", 1, 1, 1)), clock)
	d.Warriors = []string{"Vanguard"}
	if _, err := d.Run(); err == nil || !strings.Contains(err.Error(), "Vanguard is draining") {
		t.Fatalf("err = %v", err)
	}
	if f.Count("tag ") != 0 || f.Count("tp ") != 0 {
		t.Errorf("a warrior was touched: %v", f.Cmds)
	}
}

// The squads no longer hold a draining unit, so arming first would answer for
// it with their refusal.
func TestADuelNamesTheDrainingUnitBeforeItArms(t *testing.T) {
	r := newDuelRig()
	sim := r.f.Respond
	r.f.Respond = func(cmd string) (string, error) {
		if cmd == "testfor @a[tag=crew_draining]" {
			return "Found Agate", nil
		}
		return sim(cmd)
	}
	r.d.Policy = unarmable{r.d.Policy}
	if _, err := r.d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Agate is draining") {
		t.Fatalf("err = %v", err)
	}
}

type unarmable struct{ TargetPolicy }

func (unarmable) Arm(Roster) error { return errors.New("status 403") }

func TestTheConsolesLogPrefixDoesNotHideADrainingUnit(t *testing.T) {
	s := newFakeServer(map[string]string{
		"testfor @a[tag=crew_draining]": "[2026-12-26 03:04:00:839 INFO] Found Rusty, Slate",
	})
	if err := refuseDraining(s.console(), []string{"Slate"}); err == nil || !strings.Contains(err.Error(), "Slate is draining") {
		t.Errorf("err = %v", err)
	}
	if err := refuseDraining(s.console(), []string{"Tinder"}); err != nil {
		t.Errorf("a unit not named was refused: %v", err)
	}
}

func TestAMatchDoesNotGoOnUncheckedForDrainingUnits(t *testing.T) {
	f := &FakeConsole{Respond: func(string) (string, error) { return "", errors.New("console gone") }}
	if err := refuseDraining(f, []string{"Rusty"}); err == nil {
		t.Error("an unread check passed")
	}
}

func TestADragonTestRefusesADrainingUnit(t *testing.T) {
	s := newEndSim()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "testfor @a[tag=crew_draining]" {
			return "Found Slate", nil
		}
		return s.Exec(cmd)
	}}
	if _, err := newDragonTest(f).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Slate is draining") {
		t.Fatalf("err = %v", err)
	}
	if f.Count("execute as") != 0 {
		t.Errorf("a warrior was moved: %v", f.Cmds)
	}
}
