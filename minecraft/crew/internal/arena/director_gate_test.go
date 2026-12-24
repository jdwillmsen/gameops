package arena

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const gateClose = "fill -3 64 -709 3 67 -709 iron_bars replace air"

func gateRun(t *testing.T, reply func(cmd string) (string, error, bool), edit func(*Director)) (*FakeConsole, error) {
	t.Helper()
	s := newSim()
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		if reply != nil {
			if out, err, ok := reply(cmd); ok {
				return out, err
			}
		}
		return s.Exec(cmd)
	}}
	d := newDirector(f, testBook(wave("One", "zombie", 1, 1, 1)), newFakeClock())
	if edit != nil {
		edit(d)
	}
	_, err := d.Run()
	return f, err
}

func TestRunClosesTheStartGateItOpened(t *testing.T) {
	f, err := gateRun(t, nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if f.Count(gateClose) != 1 {
		t.Fatalf("gate closes = %d, want 1", f.Count(gateClose))
	}
	if !before(f.Cmds, gateClose, "tickingarea remove crew-arena-run-0") {
		t.Error("the gate was closed after its chunks were released")
	}
}

func TestFailedRunClosesTheStartGate(t *testing.T) {
	broken := errors.New("console gone")
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		return "", broken, strings.Contains(cmd, " run summon ")
	}, nil)
	if !errors.Is(err, broken) {
		t.Fatalf("Run = %v, want the summon error", err)
	}
	if f.Count(gateClose) != 1 {
		t.Errorf("gate closes = %d, want 1", f.Count(gateClose))
	}
}

func TestInterruptedRunCleansUpAndClosesTheStartGate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		if strings.Contains(cmd, " run summon ") {
			cancel()
		}
		return "", nil, false
	}, func(d *Director) { d.Interrupt = ctx })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	for _, want := range []string{gateClose, "kill @e[tag=arena_wave]", "tickingarea remove crew-arena-run-0"} {
		if f.Count(want) != 1 {
			t.Errorf("%q sent %d times, want 1", want, f.Count(want))
		}
	}
}

func TestRunLeavesAGateItDidNotOpen(t *testing.T) {
	open := testLayout().StartGate.Open
	cases := map[string]struct {
		reply func(string) (string, error, bool)
		edit  func(*Director)
	}{
		"already clear": {reply: func(cmd string) (string, error, bool) { return "[INFO] 0 blocks filled", nil, cmd == open }},
		"not asked":     {edit: func(d *Director) { d.OpenStartGate = false }},
	}
	for name, c := range cases {
		f, err := gateRun(t, c.reply, c.edit)
		if err != nil {
			t.Fatalf("%s: Run: %v", name, err)
		}
		if f.Count(gateClose) != 0 {
			t.Errorf("%s: the gate was closed", name)
		}
	}
}

func TestFilledNothing(t *testing.T) {
	for out, want := range map[string]bool{
		"":                         false,
		"[INFO] 0 blocks filled":   true,
		"No blocks were filled":    true,
		"[INFO] 198 blocks filled": false,
		"[INFO] 10 blocks filled":  false,
		"[INFO] 0 blocks filled\n[INFO] 7 blocks filled": false,
	} {
		if got := filledNothing(out); got != want {
			t.Errorf("filledNothing(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestSeriesStopsAtAnInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runs := 0
	err := RunSeries(3, func() (*Director, error) {
		runs++
		d := newDirector(&FakeConsole{}, testBook(wave("One", "zombie", 1, 1, 1)), newFakeClock())
		d.Interrupt = ctx
		d.Warriors = []string{"Rusty"}
		d.WarriorKits = []string{"vanguard/t5"}
		d.Units = fakeTotals{}
		return d, nil
	}, func(SeriesRun) {})
	if !errors.Is(err, context.Canceled) || runs != 1 {
		t.Errorf("series = %v after %d runs, want context.Canceled after 1", err, runs)
	}
}

type fakeTotals struct{}

func (fakeTotals) Taken(context.Context, []string) (map[string]float64, error) { return nil, nil }

func (fakeTotals) Totals(context.Context, []string) (map[string]UnitDamage, error) { return nil, nil }
