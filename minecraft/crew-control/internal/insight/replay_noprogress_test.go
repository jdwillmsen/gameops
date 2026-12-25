package insight

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

// The stream below is made up. It shows the rule's behaviour on the shapes of
// work described, not that live units behave this way.

const (
	replayLen = 150 * time.Minute
	hangAt    = 95 * time.Minute
	idleAt    = 115 * time.Minute
	recoverAt = 135 * time.Minute
)

// phaseAt is a 20 minute Minecraft day: ten of daylight, then dusk and night.
func phaseAt(d time.Duration) string {
	switch m := d % (20 * time.Minute); {
	case m < 10*time.Minute:
		return "day"
	case m < 11*time.Minute:
		return "dusk"
	case m < 19*time.Minute:
		return "night"
	}
	return "dawn"
}

// cycle is which run of period a moment falls in, and when that run began.
func cycle(d, period time.Duration) (int, time.Duration) {
	n := d / period
	return int(n), n * period
}

func fleetAt(at time.Time) map[string]UnitNow {
	d := at.Sub(t0)
	base := func() UnitNow {
		u := well(at)
		u.DayPhase = phaseAt(d)
		return u
	}
	run := func(template string, period, step time.Duration) UnitNow {
		u := base()
		n, start := cycle(d, period)
		u.Task, u.Template = template+strconv.Itoa(n), template
		u.ProgressAt = t0.Add(start + (d-start)/step*step)
		// A walk has movement only; the rest count something.
		if template != "goto" {
			u.Progress = int((d - start) / step)
		}
		return u
	}
	out := map[string]UnitNow{
		// Short hauls, a counter step every ten seconds.
		"hauler": run("haul", 2*time.Minute, 10*time.Second),
		// Shaft and build runs far longer than the threshold.
		"miner":   run("mine_shaft", 25*time.Minute, 40*time.Second),
		"builder": run("build_blueprint", 40*time.Minute, 3*time.Minute),
		// A long walk reports no counter, only movement.
		"walker": run("goto", 18*time.Minute, 30*time.Second),
		// Follows a player and stands where they stand.
		"guard": run("follow", 30*time.Minute, 30*time.Minute),
		// Parked: nothing queued for hours.
		"spare": base(),
	}
	// Sleeps through each night with work already queued, takes it at dawn.
	sleeper := run("gather_and_deposit", 5*time.Minute, 20*time.Second)
	if p := phaseAt(d); p == "dusk" || p == "night" {
		n, _ := cycle(d, 20*time.Minute)
		sleeper = base()
		sleeper.Waiting = "night" + strconv.Itoa(n)
	}
	out["sleeper"] = sleeper
	// Between farm runs the next one waits half a minute; some polls are lost.
	farmer := run("farm", 6*time.Minute, 30*time.Second)
	if _, start := cycle(d, 6*time.Minute); d-start < 30*time.Second {
		n, _ := cycle(d, 6*time.Minute)
		farmer.Task, farmer.Template, farmer.Waiting = "", "", "farm"+strconv.Itoa(n)
	}
	if d%(13*time.Minute) < time.Minute {
		farmer.Seen = at.Add(-time.Minute)
	}
	out["farmer"] = farmer
	// Down for ten minutes with work queued, then dead for one.
	flaky := run("haul", 3*time.Minute, 15*time.Second)
	switch {
	case d >= 42*time.Minute && d < 52*time.Minute:
		flaky = UnitNow{Waiting: "kept"}
	case d >= 80*time.Minute && d < 81*time.Minute:
		flaky.Dead = true
	}
	out["flaky"] = flaky
	// Smelts full stacks, standing still with nothing counted until it
	// collects, then hangs on a craft, a kind nobody has ten runs of.
	smith := run("smelt", 12*time.Minute, 10*time.Second)
	smith.Skill = "smelt"
	if _, start := cycle(d, 12*time.Minute); d-start < 64*10*time.Second+5*time.Second {
		smith.ProgressAt, smith.Progress = t0.Add(start), 0
	} else {
		smith.Progress = 64
	}
	if d >= hangAt && d < recoverAt {
		smith = base()
		smith.Task, smith.Template, smith.ProgressAt = "hung", "craft", t0.Add(hangAt)
	}
	out["smith"] = smith
	// Stops taking the work queued for it.
	porter := run("withdraw", 4*time.Minute, 20*time.Second)
	if d >= idleAt && d < recoverAt {
		porter = base()
		porter.Waiting = "ignored"
	}
	out["porter"] = porter
	return out
}

func TestReplayNoProgress(t *testing.T) {
	m := events.NewMemory()
	r := NewRunner(m, NewTracker())
	r.Activity = func(context.Context) map[string]UnitNow { return fleetAt(r.Now()) }

	last := map[string]string{}
	firstSeen := map[string]time.Duration{}
	resolved := map[string]time.Duration{}
	for d := time.Duration(0); d <= replayLen; d += Tick {
		at := t0.Add(d)
		for unit, u := range fleetAt(at) {
			if u.Task == last[unit] {
				continue
			}
			if last[unit] != "" && u.Online {
				appendAll(t, m, stored(unit, at, "task_done", ""))
			}
			if u.Task != "" {
				appendAll(t, m, stored(unit, at, "task_started", ""))
			}
			last[unit] = u.Task
		}
		r.Now = func() time.Time { return at }
		r.Once(context.Background())
		for _, in := range r.Tracker.List() {
			k := in.Rule + "/" + in.Unit + "/" + strconv.Itoa(int(in.ID))
			if _, ok := firstSeen[k]; !ok {
				firstSeen[k] = in.FirstSeen.Sub(t0)
			}
			if in.State == StateResolved {
				resolved[k] = in.ResolvedAt.Sub(t0)
			}
		}
	}
	for k, at := range firstSeen {
		t.Logf("%s fired at %s, resolved at %s", k, at, resolved[k])
	}
	want := map[string]bool{"R7/smith/": false, "R7/porter/": false}
	for k, at := range firstSeen {
		unit := k[:strings.LastIndexByte(k, '/')+1]
		if _, ok := want[unit]; !ok {
			t.Errorf("false warning %s at %s", k, at)
			continue
		}
		want[unit] = true
		if at < hangAt || at > recoverAt || resolved[k] < recoverAt || resolved[k] > recoverAt+time.Minute {
			t.Errorf("%s fired at %s and resolved at %s", k, at, resolved[k])
		}
	}
	if len(firstSeen) != 2 || !want["R7/smith/"] || !want["R7/porter/"] {
		t.Errorf("caught %v", firstSeen)
	}
}
