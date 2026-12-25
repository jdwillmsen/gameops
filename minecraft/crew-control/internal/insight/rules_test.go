package insight

import (
	"slices"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

var t0 = time.Date(2026, 10, 23, 6, 21, 0, 0, time.UTC)

type gen struct{ id int64 }

func (g *gen) ev(unit string, at time.Time, kind, reason string) unitlog.Event {
	g.id++
	return unitlog.Event{ID: g.id, Unit: unit, At: at, Kind: kind, Reason: reason}
}

// steady emits perMin completions every minute from..to.
func (g *gen) steady(unit string, from, to time.Time, perMin int) []unitlog.Event {
	var out []unitlog.Event
	for m := from; m.Before(to); m = m.Add(time.Minute) {
		for i := 0; i < perMin; i++ {
			out = append(out, g.ev(unit, m.Add(time.Duration(i)*time.Second), unitlog.KindTaskDone, ""))
		}
	}
	return out
}

func (g *gen) fails(unit string, from time.Time, n int, reason string) []unitlog.Event {
	var out []unitlog.Event
	for i := 0; i < n; i++ {
		out = append(out, g.ev(unit, from.Add(time.Duration(i)*20*time.Second), unitlog.KindTaskFailed, reason))
	}
	return out
}

func TestZeroSuccess(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		name string
		mk   func(g *gen) []unitlog.Event
		now  time.Time
		want int
	}{
		{"three same-reason failures, quiet five minutes", func(g *gen) []unitlog.Event {
			return g.fails("u", t0, 6, "no axe")
		}, t0.Add(5 * time.Minute), 6},
		{"too early to call", func(g *gen) []unitlog.Event {
			return g.fails("u", t0, 6, "no axe")
		}, t0.Add(4 * time.Minute), 0},
		{"only two failures", func(g *gen) []unitlog.Event {
			return g.fails("u", t0, 2, "no axe")
		}, t0.Add(6 * time.Minute), 0},
		{"mixed reasons break the run", func(g *gen) []unitlog.Event {
			return append(g.fails("u", t0, 3, "no axe"), g.fails("u", t0.Add(time.Minute), 2, "no path")...)
		}, t0.Add(6 * time.Minute), 0},
		{"a recent success clears it", func(g *gen) []unitlog.Event {
			es := g.fails("u", t0, 5, "no axe")
			return append(es, g.ev("u", t0.Add(4*time.Minute), unitlog.KindTaskDone, ""))
		}, t0.Add(6 * time.Minute), 0},
		{"old success, fresh failures", func(g *gen) []unitlog.Event {
			es := []unitlog.Event{g.ev("u", t0, unitlog.KindTaskDone, "")}
			return append(es, g.fails("u", t0.Add(8*time.Minute), 3, "no axe")...)
		}, t0.Add(9 * time.Minute), 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := ZeroSuccess(cfg, c.now, "u", c.mk(&gen{}))
			got := 0
			if f != nil {
				got = len(f.Evidence)
			}
			if got != c.want {
				t.Fatalf("evidence = %d, want %d", got, c.want)
			}
		})
	}
}

func TestThroughput(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		name string
		mk   func(g *gen) []unitlog.Event
		now  time.Time
		want bool
	}{
		{"steady unit is quiet", func(g *gen) []unitlog.Event {
			return g.steady("u", t0, t0.Add(30*time.Minute), 4)
		}, t0.Add(30 * time.Minute), false},
		{"drop to nothing alarms", func(g *gen) []unitlog.Event {
			return g.steady("u", t0, t0.Add(25*time.Minute), 4)
		}, t0.Add(30 * time.Minute), true},
		{"a one-completion dip in one minute is not an alarm", func(g *gen) []unitlog.Event {
			es := g.steady("u", t0, t0.Add(29*time.Minute), 4)
			return append(es, g.steady("u", t0.Add(29*time.Minute), t0.Add(30*time.Minute), 3)...)
		}, t0.Add(30 * time.Minute), false},
		{"too little history gives no verdict", func(g *gen) []unitlog.Event {
			return g.steady("u", t0, t0.Add(5*time.Minute), 4)
		}, t0.Add(12 * time.Minute), false},
		{"a unit that never worked has no baseline to drop from", func(g *gen) []unitlog.Event {
			return g.fails("u", t0, 3, "no axe")
		}, t0.Add(30 * time.Minute), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := Throughput(cfg, c.now, "u", c.mk(&gen{}))
			if (f != nil) != c.want {
				t.Fatalf("alarm = %v, want %v", f != nil, c.want)
			}
		})
	}
}

func TestLongTasks(t *testing.T) {
	cfg := DefaultConfig()
	mk := func(d time.Duration, n int) []time.Duration {
		out := make([]time.Duration, n)
		for i := range out {
			out[i] = d
		}
		return out
	}
	cases := []struct {
		name    string
		hist    []time.Duration
		elapsed time.Duration
		want    bool
	}{
		{"zero MAD haul: slightly slower is not flagged", mk(200*time.Millisecond, 20), 900 * time.Millisecond, false},
		{"zero MAD haul: far slower is flagged", mk(200*time.Millisecond, 20), 2 * time.Minute, true},
		{"gather within range", mk(17*time.Second, 20), 20 * time.Second, false},
		{"gather far over range", mk(17*time.Second, 20), 2 * time.Minute, true},
		{"nine finished runs are too few", mk(17*time.Second, 9), 600 * time.Second, false},
		{"ten finished runs are enough", mk(17*time.Second, 10), 600 * time.Second, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			open := []OpenTask{{StartID: 1, Unit: "u", Template: "tpl", Since: t0}}
			got := LongTasks(cfg, t0.Add(c.elapsed), open, map[string][]time.Duration{"tpl": c.hist})
			if (len(got) == 1) != c.want {
				t.Fatalf("flagged = %v, want %v", len(got) == 1, c.want)
			}
		})
	}
}

func TestLongTasksNeedARealMarginOverTheUsualTime(t *testing.T) {
	secs := func(ds ...int) []time.Duration {
		out := make([]time.Duration, len(ds))
		for i, d := range ds {
			out[i] = time.Duration(d) * time.Second
		}
		return out
	}
	// Median 17 s, longest normal run 41 s.
	short := secs(12, 14, 15, 16, 17, 17, 18, 19, 22, 41)
	// Median 10 minutes, spread wide enough for a limit near 911 s.
	long := secs(480, 540, 540, 540, 600, 600, 660, 660, 660, 720)
	// No spread at all: only the 5% floor sets the limit, 105 s over the median.
	steady := secs(600, 600, 600, 600, 600, 600, 600, 600, 600, 600)
	for _, c := range []struct {
		name    string
		hist    []time.Duration
		elapsed time.Duration
		want    bool
	}{
		{"short task a little over its usual range", short, 40 * time.Second, false},
		{"short task one minute over the median", short, 77 * time.Second, false},
		{"stuck short task", short, 78 * time.Second, true},
		{"long task inside its own spread", long, 911 * time.Second, false},
		{"long task past its own spread", long, 912 * time.Second, true},
		{"steady long task slightly over", steady, 705 * time.Second, false},
		{"steady long task past the floor", steady, 706 * time.Second, true},
	} {
		open := []OpenTask{{StartID: 1, Unit: "u", Template: "tpl", Since: t0}}
		got := LongTasks(DefaultConfig(), t0.Add(c.elapsed), open, map[string][]time.Duration{"tpl": c.hist})
		if (len(got) == 1) != c.want {
			t.Errorf("%s: flagged = %v, want %v", c.name, len(got) == 1, c.want)
		}
	}
}

func TestEvaluateCommonModeSuppressesUnits(t *testing.T) {
	cfg := DefaultConfig()
	g := &gen{}
	var es []unitlog.Event
	units := []string{"a", "b", "c", "d"}
	for _, u := range units {
		es = append(es, g.steady(u, t0, t0.Add(25*time.Minute), 4)...)
	}
	now := t0.Add(30 * time.Minute)
	for i := 0; i < 6; i++ {
		es = append(es, g.ev("a", now.Add(-time.Duration(i)*10*time.Second), unitlog.KindSession, ""))
	}
	got := Evaluate(cfg, Input{Now: now, Events: es}, nil)
	rules := map[string]int{}
	for _, f := range got {
		rules[f.Rule]++
	}
	if rules[RuleCommonMode] != 1 || rules[RuleThroughput] != 0 {
		t.Fatalf("rules = %v, want one R4 and no per-unit R2", rules)
	}
}

func TestEvaluateWithoutSessionErrorsKeepsUnitInsights(t *testing.T) {
	cfg := DefaultConfig()
	g := &gen{}
	var es []unitlog.Event
	for _, u := range []string{"a", "b", "c", "d"} {
		es = append(es, g.steady(u, t0, t0.Add(25*time.Minute), 4)...)
	}
	got := Evaluate(cfg, Input{Now: t0.Add(30 * time.Minute), Events: es}, nil)
	n := 0
	for _, f := range got {
		if f.Rule == RuleCommonMode {
			t.Fatal("R4 without session errors")
		}
		if f.Rule == RuleThroughput {
			n++
		}
	}
	if n != 4 {
		t.Fatalf("R2 count = %d, want 4", n)
	}
}

func TestEvaluateHaulersStayQuiet(t *testing.T) {
	// Hundreds of completions a minute are normal for a hauler, and a
	// fleet-wide baseline would have flagged them; per-unit ones do not.
	g := &gen{}
	es := g.steady("hauler", t0, t0.Add(30*time.Minute), 30)
	if got := Evaluate(DefaultConfig(), Input{Now: t0.Add(30 * time.Minute), Events: es}, nil); len(got) != 0 {
		t.Fatalf("findings = %v", got)
	}
}

func TestCommonModeNeedsMoreThanOneUnit(t *testing.T) {
	g := &gen{}
	es := g.steady("a", t0, t0.Add(25*time.Minute), 4)
	now := t0.Add(30 * time.Minute)
	for i := 0; i < 6; i++ {
		es = append(es, g.ev("a", now.Add(-time.Duration(i)*10*time.Second), unitlog.KindSession, ""))
	}
	for _, f := range Evaluate(DefaultConfig(), Input{Now: now, Events: es}, nil) {
		if f.Rule == RuleCommonMode {
			t.Fatal("R4 from a single working unit")
		}
	}
}

func TestCommonModeIgnoresErrorsFromIdleUnits(t *testing.T) {
	g := &gen{}
	var es []unitlog.Event
	for _, u := range []string{"a", "b", "c"} {
		es = append(es, g.steady(u, t0, t0.Add(25*time.Minute), 4)...)
	}
	now := t0.Add(30 * time.Minute)
	for i := 0; i < 6; i++ {
		es = append(es, g.ev("parked", now.Add(-time.Duration(i)*10*time.Second), unitlog.KindSession, ""))
	}
	for _, f := range Evaluate(DefaultConfig(), Input{Now: now, Events: es}, nil) {
		if f.Rule == RuleCommonMode {
			t.Fatal("R4 from a unit that was not working")
		}
	}
}

// A hauler's work arrives as one roll-up per clock minute, written as the
// minute ends. It must read as steady work, not as a unit that stopped.
func TestThroughputCountsRollUps(t *testing.T) {
	cfg := DefaultConfig()
	g := &gen{}
	end := t0.Add(time.Duration(cfg.BaselineMinutes+cfg.RecentMinutes) * time.Minute).Truncate(time.Minute)
	var es []unitlog.Event
	for m := t0.Truncate(time.Minute); m.Before(end); m = m.Add(time.Minute) {
		e := g.ev("u", m.Add(time.Second), unitlog.KindTaskRollup, "")
		e.Count = 25
		es = append(es, e)
	}
	dip := slices.Clone(es)
	for i := len(dip) - cfg.RecentMinutes; i < len(dip); i++ {
		dip[i].Count = 24
	}
	if f := Throughput(cfg, end.Add(storeLag), "u", dip); f != nil {
		t.Fatalf("one haul a minute fewer raised %+v", f)
	}
	// The minute that just ended has not reached the store yet.
	if f := Throughput(cfg, end.Add(time.Second), "u", es[:len(es)-1]); f != nil {
		t.Fatalf("a steady hauler raised %+v", f)
	}
	if f := Throughput(cfg, end.Add(time.Duration(cfg.RecentMinutes)*time.Minute+storeLag), "u", es); f == nil {
		t.Fatal("a hauler that stopped raised nothing")
	}
	if f := ZeroSuccess(cfg, end, "u", append(es, g.fails("u", end.Add(-time.Minute), 3, "no axe")...)); f != nil {
		t.Fatalf("a hauler with recent hauls raised %+v", f)
	}
}

// work emits perMin completions of one template every minute from..to, as the
// store holds them: one roll-up a minute for hauls, else a start and a finish.
func (g *gen) work(unit, template string, from, to time.Time, perMin int) []unitlog.Event {
	var out []unitlog.Event
	for m := from; m.Before(to); m = m.Add(time.Minute) {
		if template == "haul" {
			e := g.ev(unit, m.Add(time.Second), unitlog.KindTaskRollup, "")
			e.Template, e.Count = template, perMin
			out = append(out, e)
			continue
		}
		for i := range perMin {
			s := g.ev(unit, m.Add(time.Duration(2*i+1)*time.Second), unitlog.KindTaskStarted, "")
			d := g.ev(unit, m.Add(time.Duration(2*i+2)*time.Second), unitlog.KindTaskDone, "")
			s.Template, d.Template = template, template
			out = append(out, s, d)
		}
	}
	return out
}

// raisedDuring ticks Throughput from..to and returns when it first warned,
// seeing at each tick only what had happened by then.
func raisedDuring(es []unitlog.Event, from, to time.Time) (time.Time, bool) {
	for now := from; !now.After(to); now = now.Add(Tick) {
		n := 0
		for n < len(es) && !es[n].At.After(now) {
			n++
		}
		if Throughput(DefaultConfig(), now, "u", es[:n]) != nil {
			return now, true
		}
	}
	return time.Time{}, false
}

func TestThroughputChangeOfJob(t *testing.T) {
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	cases := []struct {
		name string
		mk   func(g *gen) []unitlog.Event
	}{
		{"hauling to a job of one task a minute", func(g *gen) []unitlog.Event {
			return append(g.work("u", "haul", m(0), m(30), 25), g.work("u", "mine_shaft", m(30), m(60), 1)...)
		}},
		{"hauling to one task that outlasts the window", func(g *gen) []unitlog.Event {
			s := g.ev("u", m(30).Add(time.Second), unitlog.KindTaskStarted, "")
			s.Template = "mine_shaft"
			return append(g.work("u", "haul", m(0), m(30), 25), s)
		}},
		{"a slow spell and back to hauling", func(g *gen) []unitlog.Event {
			es := append(g.work("u", "haul", m(0), m(30), 25), g.work("u", "mine_shaft", m(30), m(38), 1)...)
			// Hauling resumes late in a minute, so that minute is a partial one.
			back := g.work("u", "haul", m(38).Add(50*time.Second), m(39), 3)
			return append(append(es, back...), g.work("u", "haul", m(39), m(60), 25)...)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if at, ok := raisedDuring(c.mk(&gen{}), m(25), m(60)); ok {
				t.Fatalf("warned at %v", at.Sub(t0))
			}
		})
	}
}

func TestThroughputDropOnTheSameJob(t *testing.T) {
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	cases := []struct {
		name string
		mk   func(g *gen) []unitlog.Event
	}{
		{"hauling slows", func(g *gen) []unitlog.Event {
			return append(g.work("u", "haul", m(0), m(30), 25), g.work("u", "haul", m(30), m(40), 2)...)
		}},
		{"hauling stops", func(g *gen) []unitlog.Event {
			return g.work("u", "haul", m(0), m(30), 25)
		}},
		{"a new job stops once it has a baseline of its own", func(g *gen) []unitlog.Event {
			return append(g.work("u", "haul", m(0), m(15), 25), g.work("u", "mine_shaft", m(15), m(30), 4)...)
		}},
		{"a haul that never finishes", func(g *gen) []unitlog.Event {
			s := g.ev("u", m(30).Add(time.Second), unitlog.KindTaskStarted, "")
			s.Template = "haul"
			return append(g.work("u", "haul", m(0), m(30), 25), s)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, ok := raisedDuring(c.mk(&gen{}), m(25), m(40)); !ok {
				t.Fatal("never warned")
			}
		})
	}
}

func TestThroughputEvidenceIsFromTheSameJob(t *testing.T) {
	g := &gen{}
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	es := g.work("u", "haul", m(0), m(27), 25)
	other := g.work("u", "mine_shaft", m(27), m(28), 1)
	es = append(append(es, other...), g.work("u", "haul", m(28), m(30), 2)...)
	f := Throughput(DefaultConfig(), m(30).Add(storeLag), "u", es)
	if f == nil {
		t.Fatal("a slowed hauler raised nothing")
	}
	for _, e := range other {
		if slices.Contains(f.Evidence, e.ID) {
			t.Fatalf("evidence %v cites another job's event %d", f.Evidence, e.ID)
		}
	}
}
