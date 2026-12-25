// Package insight turns the unit event stream into a small set of findings
// with deterministic rules: no model, no randomness, no state. Every rule is
// a pure function over event slices, so a replay of recorded history and the
// live tick run identical code, and a finding always names the events it
// rests on.
package insight

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

const (
	RuleZeroSuccess = "R1"
	RuleThroughput  = "R2"
	RuleLongTask    = "R3"
	RuleCommonMode  = "R4"
	// RuleWorldDiverges is R6: one world's rate on a task type sits outside
	// the band the other worlds set.
	RuleWorldDiverges = "R6"

	SevWarn = "warn"
	SevCrit = "crit"
)

// Config holds every threshold. Each exists for a reason recorded in the
// rule catalogue, so none is a bare magic number.
type Config struct {
	// R1: this many consecutive failures with one reason and no success
	// for R1Quiet.
	R1Failures int
	R1Quiet    time.Duration

	// R2: EWMA chart on per-minute useful completions. The baseline is the
	// BaselineMinutes before the Recent window; with fewer than MinSamples
	// minutes of history there is no verdict.
	Lambda          float64
	K               float64
	BaselineMinutes int
	RecentMinutes   int
	MinSamples      int
	SigmaFloor      float64

	// R3: per-template duration threshold median + R3K*sigma, where sigma
	// is the scaled MAD floored at SigmaFloorFrac of the median and at
	// SigmaFloorMin. The threshold is never less than R3MinExcess of running
	// time over the median.
	R3K            float64
	R3MinExcess    time.Duration
	SigmaFloorFrac float64
	SigmaFloorMin  time.Duration

	// R4: this share of working units, and never fewer than CommonUnits,
	// raising R2 within CommonWindow, with at least CommonErrors session
	// errors from working units in it.
	CommonShare  float64
	CommonUnits  int
	CommonWindow time.Duration
	CommonErrors int

	// R6: over R6Window, a world's completions per unit-hour of one template
	// are compared with the median of the other worlds' rates. Both sides
	// need R6MinUnitHours of exposure, each other world must itself have
	// finished R6MinDone of the template, and at least two other worlds must
	// qualify. The world diverges when it lies outside the median by more
	// than R6Band of the median and by at least R6MinDelta per unit-hour.
	R6Window       time.Duration
	R6Band         float64
	R6MinUnitHours float64
	R6MinDone      int
	R6MinDelta     float64

	// R7: how long work may run or wait with nothing moving, the health under
	// which a unit is taken to be resting, and the age at which its last poll
	// is too old to judge.
	StallAfter   time.Duration
	StallHealth  float32
	StallPollAge time.Duration
	// SmeltAfter is StallAfter for a unit at a furnace.
	SmeltAfter time.Duration

	// R8: this many drops within ReconnectWindow, held until ReconnectQuiet
	// passes without one. A drop shared by CommonShare of a world within
	// SharedWithin is not the unit's own. A status drop and a lost session
	// within SameOutage are one drop.
	ReconnectDrops  int
	ReconnectWindow time.Duration
	ReconnectQuiet  time.Duration
	SharedWithin    time.Duration
	SameOutage      time.Duration

	// R2 after a unit comes back: see upToSpeed. A second return within
	// RejoinEvery is given nothing. JoinLimit is how long a unit that is
	// online may take to be in the world before those minutes count.
	RejoinSettle time.Duration
	RejoinLimit  time.Duration
	RejoinEvery  time.Duration
	JoinLimit    time.Duration

	// R9: how long a unit with work due may run and finish nothing.
	IdleAfter time.Duration
}

func DefaultConfig() Config {
	return Config{
		R1Failures: 3, R1Quiet: 5 * time.Minute,
		Lambda: 0.2, K: 3, BaselineMinutes: 20, RecentMinutes: 5, MinSamples: 10, SigmaFloor: 0.5,
		// A task of seconds varies by more than its spread predicts: on the
		// lab, normal runs ended up to 32 s over an 18 s median. A minute is
		// about twice that, and well inside R7's StallAfter.
		R3K: 3.5, SigmaFloorFrac: 0.05, SigmaFloorMin: time.Second, R3MinExcess: time.Minute,
		CommonShare: 0.5, CommonUnits: 2, CommonWindow: 2 * time.Minute, CommonErrors: 5,
		R6Window: time.Hour, R6Band: 0.5, R6MinUnitHours: 1, R6MinDone: 5, R6MinDelta: 1,
		// Five minutes is R1Quiet again: over three times the poller's 90 s
		// stuck mark and longer than a rest or a kit visit, yet inside the
		// 15 minutes after which a unit fails its own task and inside one
		// ten-minute Minecraft day, since dusk restarts the clock. 12 is the
		// health a unit waits for before starting a task.
		StallAfter: 5 * time.Minute, StallHealth: 12, StallPollAge: 30 * time.Second,
		// A full stack cooks for under 11 minutes with nothing counted, and a
		// unit fails its own task after 15; past 16 neither explains it. A night
		// in the shelter pauses both, unseen here.
		SmeltAfter: 16 * time.Minute,
		// In 30 days of lab history, status drops and lost sessions together,
		// no unit reached four in 15 minutes, while three happened seven
		// times. Where one outage shows both ways the two are
		// mostly 20 to 45 s apart, the session usually timing out later. Ten quiet minutes is over twice the
		// longest even gap that reaches four.
		ReconnectDrops: 4, ReconnectWindow: 15 * time.Minute, ReconnectQuiet: 10 * time.Minute,
		SharedWithin: 30 * time.Second, SameOutage: time.Minute,
		// On the lab a unit that rejoined completed nothing, or one thing, in
		// its first one to three minutes. Two minutes past its first
		// completion, four at most, keeps those out.
		RejoinSettle: 2 * time.Minute, RejoinLimit: 4 * time.Minute, RejoinEvery: 15 * time.Minute,
		// The lab staggers joins by 6 s a unit, under three minutes for the
		// last one, before sign-in and the join itself.
		JoinLimit: 10 * time.Minute,
		// In 30 days of lab history miners, choppers and shaft units went ten
		// minutes with no task only after a failed one, bar once after a walk
		// home, and never for a night.
		IdleAfter: 10 * time.Minute,
	}
}

// Finding is one rule's verdict. Unit is empty for a fleet finding.
type Finding struct {
	Rule string
	Unit string
	// World is the world a world finding is about; empty for the others.
	World    string
	Severity string
	Evidence []int64
	// Detail is a short, coordinate-free sentence for the console, with no
	// counts or percentages: anonymous callers read it.
	Detail string
	// Attrs are the numbers behind the finding, for signed-in callers only.
	Attrs map[string]any
}

// Key is the dedupe identity: one live insight per rule, unit and world.
func (f Finding) Key() string { return f.Rule + "/" + f.Unit + "/" + f.World }

// OpenTask is a task that started and has not ended.
type OpenTask struct {
	Task     string
	StartID  int64
	Unit     string
	Template string
	Since    time.Time
}

// Input is everything one evaluation reads.
type Input struct {
	Now    time.Time
	Events []unitlog.Event
	Open   []OpenTask
	// Worlds maps each rostered unit to its world. A unit missing from it
	// falls back to the world its latest event carries.
	Worlds map[string]string
	// Online is each rostered unit's connection state now. A unit missing
	// from it is taken as connected.
	Online map[string]bool
	// Away holds, per unit, the minutes (Unix time over 60) it was away or not
	// yet up to speed again, which R2 does not sample.
	Away map[string]map[int64]bool
	// Watching is when the rules began to run. R2 judges no minute that began
	// before it: nothing says whether a unit was there to work then, and what
	// it did while nobody listened may never have been stored.
	Watching time.Time
	// Stopped is when each unit was last seen declared stopped, Now if it
	// still is. A unit never stopped is missing.
	Stopped map[string]time.Time
}

func byUnit(es []unitlog.Event) map[string][]unitlog.Event {
	m := map[string][]unitlog.Event{}
	for _, e := range es {
		m[e.Unit] = append(m[e.Unit], e)
	}
	for _, s := range m {
		sort.SliceStable(s, func(i, j int) bool {
			if !s[i].At.Equal(s[j].At) {
				return s[i].At.Before(s[j].At)
			}
			return s[i].ID < s[j].ID
		})
	}
	return m
}

// ZeroSuccess is R1. It is an absolute rule on purpose: a unit that never
// succeeds has a zero baseline, so no baseline rule can ever call it unusual.
// es must be one unit's events, oldest first.
func ZeroSuccess(cfg Config, now time.Time, unit string, es []unitlog.Event) *Finding {
	var lastDone time.Time
	var first time.Time
	for _, e := range es {
		if e.At.After(now) {
			continue
		}
		if first.IsZero() {
			first = e.At
		}
		if e.Useful() {
			lastDone = e.At
		}
	}
	quietFrom := lastDone
	if quietFrom.IsZero() {
		quietFrom = first
	}
	if quietFrom.IsZero() || now.Sub(quietFrom) < cfg.R1Quiet {
		return nil
	}
	var run []int64
	reason := ""
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.At.After(now) || e.Kind != unitlog.KindTaskFailed {
			if e.Useful() {
				break
			}
			continue
		}
		if reason == "" {
			reason = e.Reason
		}
		if e.Reason != reason {
			break
		}
		run = append(run, e.ID)
	}
	if len(run) < cfg.R1Failures {
		return nil
	}
	slices.Reverse(run)
	return &Finding{Rule: RuleZeroSuccess, Unit: unit, Severity: SevCrit, Evidence: run,
		Detail: "no completed task for " + now.Sub(quietFrom).Round(time.Second).String() + ", last failures all " + quoteReason(reason)}
}

func quoteReason(r string) string {
	if r == "" {
		return "without a reason code"
	}
	return r
}

// perMinute counts useful completions in the n whole minutes ending at end.
func perMinute(es []unitlog.Event, end time.Time, n int) []float64 {
	out := make([]float64, n)
	start := end.Add(-time.Duration(n) * time.Minute)
	for _, e := range es {
		if !e.Useful() || e.At.Before(start) || !e.At.Before(end) {
			continue
		}
		out[int(e.At.Sub(start)/time.Minute)] += float64(e.Completions())
	}
	return out
}

// storeLag keeps a minute out of the chart until the roll-up of its short
// tasks, written as the minute ends, is in the store.
const storeLag = 5 * time.Second

const sigmaFloorRate = 0.1

// currentJob is the template of the latest task the unit has touched, or empty
// when none of its events names one. es must be oldest first.
func currentJob(es []unitlog.Event, now time.Time) string {
	job := ""
	for _, e := range es {
		if e.Template != "" && !e.At.After(now) {
			job = e.Template
		}
	}
	return job
}

// onJob marks which of the n whole minutes ending at end are samples of job:
// those the unit both began and finished on it. A minute with no task belongs
// to the one before, so a unit that stops is still sampled, while a minute it
// changes job in is only part of a minute's work. Before the first named task
// the job is unknown and counts. es must be oldest first.
func onJob(es []unitlog.Event, end time.Time, n int, job string) []bool {
	start := end.Add(-time.Duration(n) * time.Minute)
	out := make([]bool, n)
	last, i := "", 0
	for m := range out {
		from := start.Add(time.Duration(m) * time.Minute)
		for ; i < len(es) && es[i].At.Before(from); i++ {
			if es[i].Template != "" {
				last = es[i].Template
			}
		}
		began := last
		for ; i < len(es) && es[i].At.Before(from.Add(time.Minute)); i++ {
			if es[i].Template != "" {
				last = es[i].Template
			}
		}
		out[m] = (began == "" || began == job) && (last == "" || last == job)
	}
	return out
}

// present unmarks the minutes in away among the len(on) ending at end.
func present(on []bool, end time.Time, away map[int64]bool) {
	start := end.Unix()/60 - int64(len(on))
	for i := range on {
		if away[start+int64(i)] {
			on[i] = false
		}
	}
}

// Throughput is R2: an EWMA control chart on the unit's own completions per
// minute, against its own recent past on the same job: a haul and a mine shaft
// differ in rate by design. It reports only a drop, and gives no verdict until
// the unit has MinSamples minutes of history on its current job. es must be one
// unit's events, oldest first.
func Throughput(cfg Config, now time.Time, unit string, es []unitlog.Event) *Finding {
	return throughput(cfg, now, unit, es, nil, time.Time{})
}

// throughput is Throughput without the minutes in away, in both windows. Too
// few baseline minutes left gives no verdict, as too little history does, and
// so does a recent window with none left.
func throughput(cfg Config, now time.Time, unit string, es []unitlog.Event, away map[int64]bool, watching time.Time) *Finding {
	end := now.Add(-storeLag).Truncate(time.Minute)
	recentStart := end.Add(-time.Duration(cfg.RecentMinutes) * time.Minute)
	var first time.Time
	for _, e := range es {
		if first.IsZero() || e.At.Before(first) {
			first = e.At
		}
	}
	if first.IsZero() {
		return nil
	}
	base := perMinute(es, recentStart, cfg.BaselineMinutes)
	// Minutes before the unit's first event are not samples of it.
	skip := 0
	if first.After(recentStart.Add(-time.Duration(cfg.BaselineMinutes) * time.Minute)) {
		skip = int(first.Sub(recentStart.Add(-time.Duration(cfg.BaselineMinutes)*time.Minute)) / time.Minute)
	}
	if skip > len(base) {
		skip = len(base)
	}
	job := currentJob(es, now)
	baseOn := onJob(es, recentStart, cfg.BaselineMinutes, job)
	present(baseOn, recentStart, away)
	var samples []float64
	for i := skip; i < len(base); i++ {
		if baseOn[i] {
			samples = append(samples, base[i])
		}
	}
	base = samples
	if len(base) < cfg.MinSamples {
		return nil
	}
	med := median(base)
	// The relative floor keeps a very steady, high-rate unit from raising a
	// drop of one task a minute; at low rates the absolute floor is larger.
	sigma := math.Max(madScale*mad(base, med), math.Max(cfg.SigmaFloor, sigmaFloorRate*med))
	z := med
	recOn := onJob(es, end, cfg.RecentMinutes, job)
	present(recOn, end, away)
	for i := range recOn {
		if recentStart.Add(time.Duration(i) * time.Minute).Before(watching) {
			recOn[i] = false
		}
	}
	t := 0.0
	for i, x := range perMinute(es, end, cfg.RecentMinutes) {
		if recOn[i] {
			z = cfg.Lambda*x + (1-cfg.Lambda)*z
			t++
		}
	}
	sigmaZ := sigma * math.Sqrt(cfg.Lambda/(2-cfg.Lambda)*(1-math.Pow(1-cfg.Lambda, 2*t)))
	if z >= med-cfg.K*sigmaZ {
		return nil
	}
	var ev []int64
	for _, e := range es {
		if e.Useful() && !e.At.Before(recentStart) && e.At.Before(end) && recOn[int(e.At.Sub(recentStart)/time.Minute)] {
			ev = append(ev, e.ID)
		}
	}
	return &Finding{Rule: RuleThroughput, Unit: unit, Severity: SevWarn, Evidence: ev,
		Detail: "completions per minute fell below its own baseline"}
}

// LongTasks is R3. history maps a template to the durations of its finished
// runs. A template that always took the same time has a zero MAD, so a long one
// needs the sigma floor and a short one R3MinExcess, or every slightly slower
// run would be flagged.
func LongTasks(cfg Config, now time.Time, open []OpenTask, history map[string][]time.Duration) []Finding {
	var out []Finding
	for _, t := range open {
		h := history[t.Template]
		if len(h) < cfg.MinSamples {
			continue
		}
		secs := make([]float64, len(h))
		for i, d := range h {
			secs[i] = d.Seconds()
		}
		med := median(secs)
		sigma := math.Max(mad(secs, med)/0.6745, math.Max(cfg.SigmaFloorFrac*med, cfg.SigmaFloorMin.Seconds()))
		limit := med + math.Max(cfg.R3K*sigma, cfg.R3MinExcess.Seconds())
		if now.Sub(t.Since).Seconds() <= limit {
			continue
		}
		out = append(out, Finding{Rule: RuleLongTask, Unit: t.Unit, Severity: SevWarn, Evidence: []int64{t.StartID},
			Detail: t.Template + " has run longer than its usual range"})
	}
	return out
}

// Evaluate runs every rule. R4 replaces the per-unit R2 findings of the units
// it explains, so one outage is one insight, not twenty.
func Evaluate(cfg Config, in Input, history map[string][]time.Duration) []Finding {
	units := byUnit(in.Events)
	names := make([]string, 0, len(units))
	for u := range units {
		names = append(names, u)
	}
	sort.Strings(names)

	var out []Finding
	for _, u := range names {
		if f := ZeroSuccess(cfg, in.Now, u, units[u]); f != nil {
			out = append(out, *f)
		}
	}

	out = append(out, Reconnects(cfg, in.Now, units, in.Worlds, in.Stopped)...)

	// Working units are those that completed something in the baseline.
	working := map[string]bool{}
	raised := map[string]*Finding{}
	for _, u := range names {
		es := units[u]
		start := in.Now.Add(-time.Duration(cfg.BaselineMinutes+cfg.RecentMinutes) * time.Minute)
		for _, e := range es {
			if e.Useful() && e.At.After(start) {
				working[u] = true
				break
			}
		}
		if !working[u] {
			continue
		}
		if f := throughput(cfg, in.Now, u, es, in.Away[u], in.Watching); f != nil {
			raised[u] = f
		}
	}

	// A unit counts toward the common cause if R2 held at any point in the
	// window, since units cross their limits a minute or two apart.
	inWindow := map[string]bool{}
	for u := range working {
		for off := time.Duration(0); off <= cfg.CommonWindow; off += 30 * time.Second {
			if throughput(cfg, in.Now.Add(-off), u, units[u], nil, in.Watching) != nil {
				inWindow[u] = true
				break
			}
		}
	}
	var sessErrs []int64
	for _, e := range in.Events {
		if e.Kind == unitlog.KindSession && working[e.Unit] && !e.At.After(in.Now) && in.Now.Sub(e.At) <= cfg.CommonWindow {
			sessErrs = append(sessErrs, e.ID)
		}
	}
	common := len(inWindow) >= cfg.CommonUnits && float64(len(inWindow)) >= cfg.CommonShare*float64(len(working)) && len(sessErrs) >= cfg.CommonErrors
	if common {
		slices.Sort(sessErrs)
		out = append(out, Finding{Rule: RuleCommonMode, Severity: SevCrit, Evidence: sessErrs,
			Detail: "most working units slowed together alongside session errors"})
	}
	for _, u := range names {
		if f, ok := raised[u]; ok && !(common && inWindow[u]) {
			out = append(out, *f)
		}
	}
	out = append(out, LongTasks(cfg, in.Now, in.Open, history)...)
	out = append(out, WorldDivergence(cfg, in)...)
	return out
}
