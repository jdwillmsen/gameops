package arena

import (
	"context"
	"strings"
	"testing"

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
