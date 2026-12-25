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

const gatewayQuery = "testfor @a[x=-3,y=64,z=-709,dx=6,dy=3,dz=0]"

func TestInterruptWhileAreasLoadRemovesThem(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		if strings.HasPrefix(cmd, "tickingarea add") {
			cancel()
		}
		return "", nil, false
	}, func(d *Director) {
		d.Interrupt = ctx
		d.Layout.Areas = append(d.Layout.Areas, Area{X0: 32, Z0: -800, X1: 63, Z1: -696})
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if f.Count("tickingarea remove crew-arena-run-0") != 1 {
		t.Errorf("the area that loaded was left behind: %v", f.Cmds)
	}
}

func TestGateWaitsForTheGatewayToEmpty(t *testing.T) {
	asked := 0
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		if cmd != gatewayQuery {
			return "", nil, false
		}
		asked++
		return "Found Rusty", nil, asked < 3
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Two occupied reads, then the empty ones it takes to believe.
	if asked != 2+zeroReads || f.Count(gateClose) != 1 || !before(f.Cmds, gatewayQuery, gateClose) {
		t.Errorf("asked %d times, closed %d", asked, f.Count(gateClose))
	}
}

func TestGateStaysOpenWhileOccupiedOrUnread(t *testing.T) {
	for name, reply := range map[string]string{"occupied": "Found Rusty", "no reply": ""} {
		out := &strings.Builder{}
		f, err := gateRun(t, func(cmd string) (string, error, bool) {
			return reply, nil, cmd == gatewayQuery
		}, func(d *Director) { d.Out = out })
		if err != nil {
			t.Fatalf("%s: Run: %v", name, err)
		}
		if f.Count(gateClose) != 0 || f.Count(gatewayQuery) != gatewayWaits+1 {
			t.Errorf("%s: closed %d, asked %d", name, f.Count(gateClose), f.Count(gatewayQuery))
		}
		if !strings.Contains(out.String(), "still open") {
			t.Errorf("%s: nothing said the gate is open", name)
		}
		if f.Count("tickingarea remove crew-arena-run-0") != 1 {
			t.Errorf("%s: cleanup did not finish", name)
		}
	}
}

// Another session's empty reply must not close the gate on a unit: one, then
// the unit seen again, starts the count over.
func TestGateDoesNotTrustALoneEmptyRead(t *testing.T) {
	asked := 0
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		if cmd != gatewayQuery {
			return "", nil, false
		}
		asked++
		if asked == 1 {
			return "ERROR: No targets matched selector", nil, true
		}
		return "Found Rusty", nil, true
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if f.Count(gateClose) != 0 {
		t.Error("one empty read closed the gate")
	}
}

const saveReady = "Data saved. Files are now ready to be copied."

func TestRunSavesTheClosedGatesBeforeReleasingTheAreas(t *testing.T) {
	f, err := gateRun(t, func(cmd string) (string, error, bool) {
		return saveReady, nil, cmd == "save query"
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, want := range []string{"save hold", "save query", "save resume"} {
		if f.Count(want) != 1 {
			t.Fatalf("%q sent %d times, want 1", want, f.Count(want))
		}
	}
	for _, pair := range [][2]string{
		{gateClose, "save hold"},
		{"save hold", "save query"},
		{"save query", "save resume"},
		{"save resume", "tickingarea remove crew-arena-run-0"},
	} {
		if !before(f.Cmds, pair[0], pair[1]) {
			t.Errorf("%q did not come before %q: %v", pair[0], pair[1], f.Cmds)
		}
	}
	held := false
	for _, cmd := range f.Cmds {
		held = held || cmd == "save hold"
		if held && strings.HasPrefix(cmd, "fill ") {
			t.Errorf("a gate was filled after the save: %q", cmd)
		}
	}
}

func TestSaveIsResumedAndAreasReleasedWhenTheSaveFails(t *testing.T) {
	broken := errors.New("console gone")
	for name, c := range map[string]struct {
		fail, ready bool
		on, says    string
		queries     int
	}{
		"hold errors":   {fail: true, on: "save hold", says: "not saved"},
		"query errors":  {fail: true, on: "save query", says: "not saved", queries: 1},
		"never ready":   {on: "save query", says: "not saved", queries: saveTries},
		"resume errors": {fail: true, ready: true, on: "save resume", says: "may still be held", queries: 1},
	} {
		out := &strings.Builder{}
		f, err := gateRun(t, func(cmd string) (string, error, bool) {
			if c.fail && cmd == c.on {
				return "", broken, true
			}
			return saveReady, nil, c.ready && cmd == "save query"
		}, func(d *Director) { d.Out = out })
		if err != nil {
			t.Fatalf("%s: Run: %v", name, err)
		}
		if got := f.Count("save query"); got != c.queries {
			t.Errorf("%s: asked %d times, want %d", name, got, c.queries)
		}
		if !before(f.Cmds, "save resume", "tickingarea remove crew-arena-run-0") {
			t.Errorf("%s: no resume before the areas were released: %v", name, f.Cmds)
		}
		if !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: output lacks %q: %s", name, c.says, out.String())
		}
	}
}
