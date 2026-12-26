package arena

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

const stillTracked = "Score 1 is in range 1 to 1"

// trackedFor answers for one objective as though a mob stayed on it for the
// first polls, or for good when polls is negative.
func trackedFor(next func(string) (string, error), objective string, polls int) func(string) (string, error) {
	return func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "scoreboard players test * "+objective+" ") && polls != 0 {
			polls--
			return stillTracked, nil
		}
		return next(cmd)
	}
}

func TestWaveThatVanishesWithoutDyingIsUnknown(t *testing.T) {
	s := newSim()
	s.marked = map[string]string{waveMark: stillTracked}
	f := &FakeConsole{Respond: s.Exec}
	d := newDirector(f, testBook(wave("One", "zombie", 2, 1, 1)), newFakeClock())
	result, err := d.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Outcome != OutcomeUnknown || result.WavesCleared != 0 {
		t.Errorf("result = %+v, want an unknown run with no wave cleared", result)
	}
	if got := RunScoreOutcome(result.Outcome); got != tactics.OutcomeAborted {
		t.Errorf("scorecard outcome = %q, want aborted", got)
	}
}

func TestWaveClearsOnceDyingMobsLeaveTheScoreboard(t *testing.T) {
	s := newSim()
	f := &FakeConsole{Respond: trackedFor(s.Exec, waveMark, markTries-1)}
	d := newDirector(f, testBook(wave("One", "zombie", 2, 1, 1)), newFakeClock())
	result, err := d.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Outcome != OutcomeCleared {
		t.Errorf("outcome = %q, want cleared", result.Outcome)
	}
}

func TestBossWaveWhoseBossVanishesIsUnknown(t *testing.T) {
	s := newSim()
	s.bossPolls, s.countStep = 2, 0
	s.marked = map[string]string{bossMark: stillTracked}
	book := testBook(Wave{Name: "Boss", Boss: true, Mobs: []Mob{{Mob: "warden", Count: 1, Tier: 1}}})
	d := newDirector(&FakeConsole{Respond: s.Exec}, book, newFakeClock())
	result, err := d.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Outcome != OutcomeUnknown || result.WavesCleared != 0 {
		t.Errorf("result = %+v, want the boss unaccounted for", result)
	}
}

func TestBossTestWhoseBossVanishesIsUnknown(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: trackedFor(s.Exec, bossMark, -1)}
	b, _ := newBossTest(f, newFakeClock())
	got, err := b.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || got[0].Outcome != BossUnknown {
		t.Fatalf("records = %+v, want one unknown", got)
	}
	if f.Count(markCommand(b.bossSelector(), bossMark)) != 1 {
		t.Error("the boss was not put on the scoreboard")
	}
}

func TestScenarioWhoseMobsVanishMeasuresNothing(t *testing.T) {
	sf, f, _ := scenarioFightRig(t, PassClear, false)
	gone, seen := trackedFor(f.Respond, waveMark, -1), false
	f.Respond = func(cmd string) (string, error) {
		if cmd == countCommand() && !seen {
			seen = true
			return "Found Zombie, Zombie, Zombie, Zombie", nil
		}
		return gone(cmd)
	}
	res, err := sf.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != tactics.OutcomeAborted {
		t.Errorf("outcome = %q, want aborted", res.Outcome)
	}
}

func TestUnreadableScoreboardProvesNothing(t *testing.T) {
	f := &FakeConsole{Respond: func(string) (string, error) {
		return "No objective was found by the name '" + waveMark + "'", nil
	}}
	d := newDirector(f, testBook(wave("One", "zombie", 1, 1, 1)), newFakeClock())
	if _, err := d.unaccounted(waveMark); err == nil {
		t.Error("a missing objective read as proof of death")
	}
}

func TestSpawnsGoOnTheScoreboardBeforeTheMarkerComesOff(t *testing.T) {
	s := testSpawn()
	s.Boss = true
	cmds := s.commands(Tier{})
	off := len(cmds) - 1
	for _, objective := range []string{waveMark, bossMark} {
		want := markCommand("@e[tag="+markerTag+"]", objective)
		found := false
		for _, cmd := range cmds[:off] {
			found = found || cmd == want
		}
		if !found {
			t.Errorf("no %q before the marker comes off in %q", want, cmds)
		}
	}
}

// assertReset checks both objectives are emptied before the first summon.
func assertReset(t *testing.T, cmds []string) {
	t.Helper()
	first := slices.IndexFunc(cmds, func(c string) bool { return strings.Contains(c, "summon ") })
	if first < 0 {
		t.Fatalf("nothing was summoned: %q", cmds)
	}
	for _, objective := range []string{"crew_arena", "crew_boss"} {
		remove := slices.Index(cmds, "scoreboard objectives remove "+objective)
		add := slices.Index(cmds, "scoreboard objectives add "+objective+" dummy")
		if remove < 0 || add <= remove || add >= first {
			t.Errorf("%s: removed at %d and added at %d, want both in order before the summon at %d", objective, remove, add, first)
		}
	}
}

func TestEveryFightEmptiesTheScoreboardFirst(t *testing.T) {
	t.Run("waves", func(t *testing.T) {
		f := &FakeConsole{Respond: newSim().Exec}
		if _, err := newDirector(f, testBook(wave("One", "zombie", 1, 1, 1)), newFakeClock()).Run(); err != nil {
			t.Fatal(err)
		}
		assertReset(t, f.Cmds)
	})
	t.Run("boss", func(t *testing.T) {
		f := &FakeConsole{Respond: newBossSim().Exec}
		b, _ := newBossTest(f, newFakeClock())
		if _, err := b.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertReset(t, f.Cmds)
	})
	t.Run("scenario", func(t *testing.T) {
		sf, f, _ := scenarioFightRig(t, PassSurvive, true)
		if _, err := sf.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertReset(t, f.Cmds)
	})
}

func TestNoScoreForIsAnEmptyScoreboard(t *testing.T) {
	f := &FakeConsole{Respond: func(string) (string, error) {
		return "No crew_arena score for director found", nil
	}}
	d := newDirector(f, testBook(wave("One", "zombie", 1, 1, 1)), newFakeClock())
	left, err := d.unaccounted(waveMark)
	if err != nil || left {
		t.Errorf("unaccounted = %v, %v; want nothing left", left, err)
	}
}

func TestBossThatNeverReachedTheScoreboardEndsTheTest(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "scoreboard players set ") {
			return "No targets matched selector", nil
		}
		return s.Exec(cmd)
	}}
	b, _ := newBossTest(f, newFakeClock())
	got, err := b.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "did not go on the scoreboard") || len(got) != 0 {
		t.Errorf("Run = %+v, %v; want a refusal and no record", got, err)
	}
}

// changedScenario answers a scenario whose mobs are seen once, then gone by
// tag, with what they became still standing.
func changedScenario(t *testing.T, mob, into string) (*ScenarioFight, *FakeConsole) {
	t.Helper()
	sf, f, _ := scenarioFightRig(t, PassClear, false)
	sf.Scenario.Mobs = []ScenarioMob{{Mob: mob, Count: 1}}
	sf.Layout.OuterRadius = 40
	sf.Scenario.Family = tactics.FamilyDefault
	next, seen := f.Respond, false
	f.Respond = func(cmd string) (string, error) {
		switch {
		case cmd == countCommand() && !seen:
			seen = true
			return "Found Hoglin", nil
		case strings.HasPrefix(cmd, "testfor @e[type="+into+",") && seen:
			return "Found Zoglin", nil
		}
		return next(cmd)
	}
	return sf, f
}

func TestScenarioWhoseMobsChangedTypeMeasuresNothing(t *testing.T) {
	for mob, into := range map[string]string{"hoglin": "zoglin", "piglin_brute": "zombie_pigman", "piglin": "zombie_pigman"} {
		t.Run(mob, func(t *testing.T) {
			sf, f := changedScenario(t, mob, into)
			res, err := sf.Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != tactics.OutcomeAborted {
				t.Errorf("outcome = %q, want aborted", res.Outcome)
			}
			kill := "kill @e[type=" + into + ",x=0,y=65,z=-760,r=40]"
			if n := f.Count(kill); n != 2 {
				t.Errorf("%q sent %d times, want before and after the fight", kill, n)
			}
		})
	}
}

func TestWaveWhoseMobsChangedTypeIsUnknown(t *testing.T) {
	s := newSim()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin") {
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "hoglin", 2, 1, 1)), newFakeClock())
	d.Layout.OuterRadius = 40
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUnknown {
		t.Errorf("outcome = %q, want unknown", result.Outcome)
	}
	if f.Count("kill @e[type=zoglin") != 2 {
		t.Errorf("changed mobs were not cleared before and after: %q", f.Cmds)
	}
}

func TestBossThatChangesTypeIsMarkedAgainWhileSeen(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: s.Exec}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob = "hoglin"
	if _, err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(markCommand(b.bossSelector(), bossMark)); n != 1+s.aliveFor {
		t.Errorf("marked %d times, want the summon and each sighting", n)
	}
}

func TestScenarioHoldsItsMobsAsSummonedEveryPoll(t *testing.T) {
	sf, f, _ := scenarioFightRig(t, PassClear, true)
	sf.Scenario.Family = tactics.FamilyDefault
	sf.Scenario.Mobs = []ScenarioMob{{Mob: "piglin_brute", Count: 2}, {Mob: "minecraft:hoglin", Count: 1}, {Mob: "hoglin", Count: 1}, {Mob: "zombie", Count: 1}}
	sf.Timeout = 30 * time.Second
	next := f.Respond
	f.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[type=") {
			return "ERROR: No targets matched selector", nil
		}
		return next(cmd)
	}
	if _, err := sf.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	polls := f.Count(countCommand())
	for _, mob := range []string{"piglin_brute", "hoglin"} {
		want := "event entity @e[tag=arena_wave,type=" + mob + "] stop_zombification_event"
		if n := f.Count(want); n == 0 || n != polls {
			t.Errorf("%q sent %d times over %d polls", want, n, polls)
		}
	}
	if f.Count("type=zombie]") != 0 {
		t.Error("a mob that does not change was held")
	}
}

func TestScenarioLostOrTimedOutAgainstChangedMobsMeasuresNothing(t *testing.T) {
	sf, f, _ := scenarioFightRig(t, PassClear, true)
	sf.Scenario.Family = tactics.FamilyDefault
	sf.Scenario.Mobs = []ScenarioMob{{Mob: "hoglin", Count: 2}}
	next := f.Respond
	f.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin") {
			return "Found Zoglin", nil
		}
		return next(cmd)
	}
	res, err := sf.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != tactics.OutcomeAborted {
		t.Errorf("outcome = %q, want aborted", res.Outcome)
	}
}

func TestWaveRunHoldsItsMobsAndScoresNothingOnceTheyChanged(t *testing.T) {
	s := newSim()
	s.countStep = 0
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin") {
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1)), newFakeClock())
	d.Layout.OuterRadius = 40
	d.WaveTimeout = 10 * time.Second
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUnknown {
		t.Errorf("outcome = %q, want unknown rather than a timeout", result.Outcome)
	}
	if f.Count(holdCommand("@e[tag=arena_wave,type=hoglin]")) < 2 {
		t.Errorf("the hoglin was not held each poll: %q", f.Cmds)
	}
}

func TestBossThatWouldChangeIsHeld(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: s.Exec}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob = "hoglin"
	if _, err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.Count(holdCommand(b.bossSelector())) == 0 {
		t.Error("the boss was not held")
	}
}

func TestBossGivenWithItsNamespaceIsStillHeldAndMarkedAgain(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: s.Exec}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob = "minecraft:hoglin"
	if _, err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(markCommand(b.bossSelector(), bossMark)); n != 1+s.aliveFor {
		t.Errorf("marked %d times, want the summon and each sighting", n)
	}
	if f.Count(holdCommand(b.bossSelector())) == 0 {
		t.Error("the boss was not held")
	}
}

// A later wave's clear has to find what an earlier one's mobs became.
func TestLaterWaveAndBossSearchForEarlierWavesByType(t *testing.T) {
	for name, last := range map[string]Wave{
		"a wave":      wave("Two", "zombie", 1, 1, 1),
		"a boss wave": {Name: "Boss", Boss: true, Mobs: []Mob{{Mob: "warden", Count: 1, Tier: 1}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSim()
			s.bossPolls = 1
			// The changed mob turns up only once the second wave is in.
			summons := 0
			f := &FakeConsole{}
			f.Respond = func(cmd string) (string, error) {
				if strings.Contains(cmd, " summon ") {
					summons++
				}
				if strings.HasPrefix(cmd, "testfor @e[type=zoglin") {
					if summons > 1 && strings.HasPrefix(sentBefore(f), "scoreboard players test ") {
						return "Found Zoglin", nil
					}
					return "ERROR: No targets matched selector", nil
				}
				return s.Exec(cmd)
			}
			d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1), last), newFakeClock())
			d.Layout.OuterRadius = 40
			result, err := d.Run()
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != OutcomeUnknown || result.WavesCleared != 1 {
				t.Errorf("result = %+v, want the first wave cleared and the second unknown", result)
			}
		})
	}
}

func TestChangedMobsAreNotKilledWithoutBounds(t *testing.T) {
	f := &FakeConsole{}
	d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1)), newFakeClock())
	d.Layout.OuterRadius = 0
	d.killTurned([]string{"hoglin"})
	if len(f.Cmds) != 0 {
		t.Errorf("sent %q", f.Cmds)
	}
	d.Layout.OuterRadius = 40
	d.killTurned([]string{"hoglin"})
	if len(f.Cmds) != 1 || !strings.Contains(f.Cmds[0], "r=40]") {
		t.Errorf("sent %q, want one bounded kill", f.Cmds)
	}
}

// becomes answers the search for a changed type once ready says so.
func becomes(next func(string) (string, error), into string, ready func(cmd string) bool) func(string) (string, error) {
	seen := false
	return func(cmd string) (string, error) {
		seen = seen || ready(cmd)
		if seen && strings.HasPrefix(cmd, "testfor @e[type="+into+",") {
			seen = false
			return "Found Zoglin", nil
		}
		return next(cmd)
	}
}

func TestBossThatChangedTypeIsUnknownEvenOnceKilled(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{}
	// Seen as something else once, during the fight, and gone again after.
	once := false
	f.Respond = func(cmd string) (string, error) {
		// Only while the boss still stands, so the check after the fight finds nothing.
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin,") && !once && s.bossPolls <= s.aliveFor {
			once = true
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob = "hoglin"
	var out strings.Builder
	b.Out = &out
	got, err := b.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Outcome != BossUnknown {
		t.Errorf("records = %+v, want unknown", got)
	}
	if n := strings.Count(out.String(), "changed type"); n != 1 {
		t.Errorf("the reason was logged %d times:\n%s", n, out.String())
	}
}

func TestScenarioSaysWhyAChangedFightIsNotScored(t *testing.T) {
	sf, f := changedScenario(t, "hoglin", "zoglin")
	var out strings.Builder
	sf.Out = &out
	if _, err := sf.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "changed type"); n != 1 {
		t.Errorf("the reason was logged %d times:\n%s%q", n, out.String(), f.Cmds)
	}
}

// A wipe after a later wave still has to find what an earlier one's mobs became.
func TestWaveWipedAfterAChangeIsUnknown(t *testing.T) {
	s := newSim()
	s.countStep = 0
	s.warriorUp["Rusty"] = true
	s.warriorOff["Rusty"] = 4
	summons := 0
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.Contains(cmd, " summon ") {
			summons++
		}
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin") && s.warriorHit["Rusty"] >= 4 {
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1)), newFakeClock())
	d.Layout.OuterRadius = 40
	d.Warriors, d.WarriorMisses = []string{"Rusty"}, 1
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUnknown || result.WarriorDeaths == 0 {
		t.Errorf("result = %+v, want a wipe scored as unknown", result)
	}
}

func TestTimeoutSearchesEveryWaveFoughtSoFar(t *testing.T) {
	s := newSim()
	s.countStep = 0
	summons := 0
	f := &FakeConsole{}
	f.Respond = func(cmd string) (string, error) {
		if strings.Contains(cmd, " summon ") {
			summons++
			if summons == 2 {
				s.countStep = 0
			}
		}
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin") && summons > 1 {
			return "Found Zoglin", nil
		}
		if cmd == countCommand() && summons == 1 && f.Count(countCommand()) > 2 {
			s.live = 0
		}
		return s.Exec(cmd)
	}
	d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1), wave("Two", "zombie", 1, 1, 2)), newFakeClock())
	d.Layout.OuterRadius = 40
	d.WaveTimeout = 20 * time.Second
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.WavesCleared != 1 || result.Outcome != OutcomeUnknown {
		t.Errorf("result = %+v, want the second wave's timeout unknown", result)
	}
}

func TestChangedMobsAreSearchedAndKilledOnlyInsideTheArena(t *testing.T) {
	for name, tt := range map[string]struct {
		outer, floor int
		want         string
	}{
		"the outer radius":      {40, 30, "r=40]"},
		"the floor without one": {0, 30, "r=30]"},
		"no radius to bound by": {0, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &FakeConsole{}
			d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1)), newFakeClock())
			d.Layout.OuterRadius, d.Layout.FloorRadius = tt.outer, tt.floor
			d.killTurned([]string{"hoglin"})
			if _, err := d.turned([]string{"hoglin"}); err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if len(f.Cmds) != 0 {
					t.Errorf("sent %q", f.Cmds)
				}
				return
			}
			for _, cmd := range f.Cmds {
				if !strings.Contains(cmd, tt.want) {
					t.Errorf("%q is not bounded by %s", cmd, tt.want)
				}
			}
		})
	}
}

// The changed mob can be killed before the wave is empty, so it has to be
// noticed while it stands.
func TestWaveChangedMobKilledMidFightIsStillUnknown(t *testing.T) {
	s := newSim()
	once := false
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[type=zoglin,") && !once && s.live > 0 {
			once = true
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "hoglin", 3, 1, 1)), newFakeClock())
	d.Layout.OuterRadius = 40
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUnknown {
		t.Errorf("outcome = %q, want unknown", result.Outcome)
	}
}

// A mob that changes after the last poll of a timed-out later wave is only
// found by the check at the end, which must cover the earlier waves' types.
func TestTimeoutChecksEarlierTypesAfterItsLastPoll(t *testing.T) {
	s := newSim()
	s.countStep = 0
	summons := 0
	f := &FakeConsole{}
	f.Respond = func(cmd string) (string, error) {
		if strings.Contains(cmd, " summon ") {
			summons++
		}
		if cmd == countCommand() && summons == 1 && f.Count(countCommand()) > 2 {
			s.live = 0
		}
		// The end check is the one search that follows another search.
		if searchesZoglin(cmd) && summons > 1 && searchesZoglin(sentBefore(f)) {
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}
	d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1), wave("Two", "zombie", 1, 1, 2)), newFakeClock())
	d.Layout.OuterRadius, d.WaveTimeout = 40, 20*time.Second
	result, err := d.Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.WavesCleared != 1 || result.Outcome != OutcomeUnknown {
		t.Errorf("result = %+v, want the second wave's timeout unknown", result)
	}
}

func searchesZoglin(cmd string) bool { return strings.HasPrefix(cmd, "testfor @e[type=zoglin,") }

// sentBefore is the command sent ahead of the one now being answered.
func sentBefore(f *FakeConsole) string {
	if len(f.Cmds) < 2 {
		return ""
	}
	return f.Cmds[len(f.Cmds)-2]
}

func TestEveryFinishedFightCarriesTheCurrentRules(t *testing.T) {
	rec := &Recorder{Meta: FightMeta{Scenario: "brute-boars"}}
	if card := rec.Finish(tactics.OutcomeWin, 40); card.Outdated() {
		t.Errorf("a new card reads as outdated: %+v", card)
	}
}

// A changed mob the squad then kills leaves nothing to find once the fight is
// over, so the scenario has to notice it while it stands.
func TestScenarioChangedMobKilledMidFightMeasuresNothing(t *testing.T) {
	sf, f, _ := scenarioFightRig(t, PassClear, true)
	sf.Scenario.Family = tactics.FamilyDefault
	sf.Scenario.Mobs = []ScenarioMob{{Mob: "hoglin", Count: 2}}
	sf.Layout.OuterRadius = 40
	next, counts, shown := f.Respond, 0, false
	f.Respond = func(cmd string) (string, error) {
		if cmd == countCommand() {
			if counts++; counts > 3 {
				return "ERROR: No targets matched selector", nil
			}
			return "Found Hoglin, Hoglin", nil
		}
		if searchesZoglin(cmd) {
			if !shown && counts > 0 && counts <= 3 {
				shown = true
				return "Found Zoglin", nil
			}
			return "ERROR: No targets matched selector", nil
		}
		return next(cmd)
	}
	res, err := sf.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != tactics.OutcomeAborted {
		t.Errorf("outcome = %q, want aborted", res.Outcome)
	}
}

func TestBossChangeVoidsOnlyTheRunItHappenedIn(t *testing.T) {
	s := newBossSim()
	shown := false
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "summon ") {
			s.bossPolls = 0
		}
		if searchesZoglin(cmd) && !shown {
			shown = true
			return "Found Zoglin", nil
		}
		return s.Exec(cmd)
	}}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob, b.Runs = "hoglin", 2
	got, err := b.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Outcome != BossUnknown || got[1].Outcome != BossKilled {
		t.Errorf("records = %+v, want the first unknown and the second killed", got)
	}
}

func TestBossFightClearsChangedMobsBeforeAndAfter(t *testing.T) {
	s := newBossSim()
	f := &FakeConsole{Respond: s.Exec}
	b, _ := newBossTest(f, newFakeClock())
	b.Mob = "hoglin"
	if _, err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var kills []int
	summon, last := -1, -1
	for i, cmd := range f.Cmds {
		switch {
		case strings.HasPrefix(cmd, "kill @e[type=zoglin,"):
			kills = append(kills, i)
		case strings.HasPrefix(cmd, "summon "):
			summon = i
		case searchesZoglin(cmd):
			last = i
		}
	}
	if len(kills) != 2 || kills[0] > summon || kills[1] < last {
		t.Errorf("kills at %v, summon at %d, last search at %d; want one before and one after", kills, summon, last)
	}
}
