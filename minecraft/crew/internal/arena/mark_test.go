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
			f := &FakeConsole{Respond: func(cmd string) (string, error) {
				if strings.Contains(cmd, " summon ") {
					summons++
				}
				if strings.HasPrefix(cmd, "testfor @e[type=zoglin") {
					if summons > 1 {
						return "Found Zoglin", nil
					}
					return "ERROR: No targets matched selector", nil
				}
				return s.Exec(cmd)
			}}
			d := newDirector(f, testBook(wave("One", "hoglin", 1, 1, 1), last), newFakeClock())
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
