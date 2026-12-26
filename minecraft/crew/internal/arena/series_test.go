package arena

import (
	"errors"
	"strings"
	"testing"
)

func TestAWarriorWithoutItsKitStopsTheRun(t *testing.T) {
	d := kittedRun(&totals{reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 0})}}, nil)
	respond := d.Console.(*FakeConsole).Respond
	d.Console.(*FakeConsole).Respond = func(cmd string) (string, error) {
		if strings.Contains(cmd, "netherite_boots") {
			return found(0), nil
		}
		return respond(cmd)
	}
	_, err := d.Run()
	if !errors.Is(err, ErrKitMissing) || !strings.Contains(err.Error(), "netherite_boots") {
		t.Fatalf("Run: %v, want the missing boots named", err)
	}
	if d.Console.(*FakeConsole).Count("run summon") != 0 {
		t.Error("mobs were spawned for a squad without its kit")
	}
}

func TestKittingEmptiesTheWarriorFirstAndChecksTheWholeKit(t *testing.T) {
	d := kittedRun(&totals{reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 0})}}, nil)
	d.WarriorKits = []string{"ranger/t5"}
	if _, err := d.Run(); err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, cmd := range d.Console.(*FakeConsole).Cmds {
		if strings.Contains(cmd, "kitwait") || strings.HasPrefix(cmd, "clear ") || strings.Contains(cmd, "function kits/") || strings.Contains(cmd, "hasitem") {
			sent = append(sent, cmd)
		}
	}
	all := strings.Join(sent, "\n")
	if len(sent) < 3 || !strings.Contains(sent[0], "kitwait") || sent[1] != `clear @a[name="Rusty",tag=!crew_draining]` || !strings.Contains(sent[2], "function kits/ranger/t5") {
		t.Fatalf("commands:\n%s", all)
	}
	for _, item := range []string{"netherite_boots", "bow", "arrow", "golden_apple", "totem_of_undying"} {
		if !strings.Contains(all, "item="+item) {
			t.Errorf("%s was not checked", item)
		}
	}
}

func TestKittingRefusesAnyoneButTheSquadsWarriorsAndLesserKits(t *testing.T) {
	for name, c := range map[string]struct{ warrior, kit string }{
		"a person":       {"ExamplePlayer", "vanguard/t5"},
		"a working unit": {"Agate", "vanguard/t5"},
		"below tier 5":   {"Rusty", "vanguard/t4"},
		"unknown role":   {"Rusty", "striker/t5"},
	} {
		d := kittedRun(nil, func(s *sim) { s.warriorUp[c.warrior] = true })
		d.Warriors, d.WarriorKits = []string{c.warrior}, []string{c.kit}
		if err := d.kitWarriors(); err == nil {
			t.Errorf("%s: kitted", name)
		}
		if sent := d.Console.(*FakeConsole).Cmds; len(sent) != 0 {
			t.Errorf("%s: the server was sent %q", name, sent)
		}
	}
}

func TestAFailedKittingGivesTheKitAgain(t *testing.T) {
	d := kittedRun(nil, nil)
	f := d.Console.(*FakeConsole)
	respond := f.Respond
	f.Respond = func(cmd string) (string, error) {
		if strings.Contains(cmd, "netherite_boots") && f.Count("function kits/") < 2 {
			return found(0), nil
		}
		return respond(cmd)
	}
	if err := d.kitWarriors(); !errors.Is(err, ErrKitMissing) {
		t.Fatalf("kitWarriors: %v", err)
	}
	if n := f.Count("function kits/vanguard/t5"); n != 2 {
		t.Errorf("kit given %d times, want again after the failed check", n)
	}
	if last := f.Cmds[len(f.Cmds)-1]; !strings.HasSuffix(last, "kitwait 0") {
		t.Errorf("last command %q, want the pack released", last)
	}
}

func TestAKitThatCannotBeGivenAgainIsWarnedAbout(t *testing.T) {
	d := kittedRun(nil, nil)
	var log strings.Builder
	d.Out = &log
	f := d.Console.(*FakeConsole)
	respond := f.Respond
	f.Respond = func(cmd string) (string, error) {
		if strings.Contains(cmd, "function kits/") {
			return "No targets matched selector", nil
		}
		if strings.Contains(cmd, "netherite_boots") {
			return found(0), nil
		}
		return respond(cmd)
	}
	if err := d.kitWarriors(); err == nil {
		t.Fatal("kitted a warrior who was not there")
	}
	if !strings.Contains(log.String(), "STILL WITHOUT ITS KIT") {
		t.Errorf("log:\n%s", log.String())
	}
}

func TestSeriesKitsEveryRunAndStopsAfterTwoFailures(t *testing.T) {
	runs, kits := 0, 0
	var reported []SeriesRun
	// Each run times out, so the second failure ends the series.
	err := RunSeries(5, func() (*Director, error) {
		runs++
		d := kittedRun(&totals{reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 0})}}, func(s *sim) { s.countStep = 0 })
		f := d.Console.(*FakeConsole)
		respond := f.Respond
		f.Respond = func(cmd string) (string, error) {
			if strings.Contains(cmd, "function kits/vanguard/t5") {
				kits++
			}
			return respond(cmd)
		}
		return d, nil
	}, func(r SeriesRun) { reported = append(reported, r) })
	if err == nil || runs != 2 || kits != 2 || len(reported) != 2 || reported[1].Failed == "" {
		t.Errorf("err = %v, runs = %d, kits = %d, reported = %+v", err, runs, kits, reported)
	}
}

func TestSeriesRefusesARunWithoutKitsOrUnitRecords(t *testing.T) {
	err := RunSeries(1, func() (*Director, error) { return kittedRun(nil, nil), nil }, func(SeriesRun) {})
	if err == nil {
		t.Error("a series ran without the units' records")
	}
}
