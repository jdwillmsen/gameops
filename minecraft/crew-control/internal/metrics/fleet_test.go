package metrics

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/gather"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

var roster3 = []string{"crew-01", "crew-02", "crew-03"}

// families gathers the registry the way a scrape would.
func families(t *testing.T, f *Fleet) map[string]*dto.MetricFamily {
	t.Helper()
	mfs, err := f.reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*dto.MetricFamily{}
	for _, mf := range mfs {
		out[mf.GetName()] = mf
	}
	return out
}

func labelsOf(m *dto.Metric) map[string]string {
	out := map[string]string{}
	for _, l := range m.GetLabel() {
		out[l.GetName()] = l.GetValue()
	}
	return out
}

// find returns the series whose labels equal want exactly, or nil. A want
// that names no world means the lab, the only world most tests have.
func find(mf *dto.MetricFamily, want map[string]string) *dto.Metric {
	if _, ok := want["world"]; !ok {
		withWorld := map[string]string{"world": roster.DefaultWorld}
		for k, v := range want {
			withWorld[k] = v
		}
		want = withWorld
	}
	for _, m := range mf.GetMetric() {
		got := labelsOf(m)
		if len(got) != len(want) {
			continue
		}
		ok := true
		for k, v := range want {
			if got[k] != v {
				ok = false
			}
		}
		if ok {
			return m
		}
	}
	return nil
}

// value is the counter or gauge for the labels, 0 when the series is absent.
func value(t *testing.T, f *Fleet, name string, labels map[string]string) float64 {
	t.Helper()
	mf := families(t, f)[name]
	if mf == nil {
		// A vector with no child yet has nothing to gather.
		return 0
	}
	m := find(mf, labels)
	if m == nil {
		return 0
	}
	switch {
	case m.Counter != nil:
		return m.Counter.GetValue()
	case m.Gauge != nil:
		return m.Gauge.GetValue()
	}
	t.Fatalf("%s is not a counter or gauge", name)
	return 0
}

func born(unit, kind, template string, took time.Duration, reason string) telemetry.Born {
	return telemetry.Born{Event: telemetry.Event{
		Unit: unit, Kind: kind, Template: template, Took: took, Reason: reason,
		At: time.Unix(1_700_000_000, 0),
	}}
}

func TestTasksAreCountedByTemplateAndOutcome(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{
		born("crew-01", "task_started", "gather_and_deposit", 0, ""),
		born("crew-01", "task_done", "gather_and_deposit", 12*time.Second, ""),
		born("crew-01", "task_started", "mine_shaft", 0, ""),
		born("crew-01", "task_failed", "mine_shaft", 30*time.Second, "no pickaxe in inventory"),
		born("crew-02", "task_cancelled", "goto", 0, ""),
		born("crew-02", "task_ended", "goto", 0, ""),
	})
	for _, c := range []struct {
		name string
		l    map[string]string
		want float64
	}{
		{"crew_fleet_tasks_started_total", map[string]string{"unit": "crew-01", "template": "gather_and_deposit"}, 1},
		{"crew_fleet_tasks_started_total", map[string]string{"unit": "crew-01", "template": "mine_shaft"}, 1},
		{"crew_fleet_tasks_finished_total", map[string]string{"unit": "crew-01", "template": "gather_and_deposit", "outcome": "done"}, 1},
		{"crew_fleet_tasks_finished_total", map[string]string{"unit": "crew-01", "template": "mine_shaft", "outcome": "failed"}, 1},
		{"crew_fleet_tasks_finished_total", map[string]string{"unit": "crew-02", "template": "goto", "outcome": "cancelled"}, 1},
		{"crew_fleet_tasks_finished_total", map[string]string{"unit": "crew-02", "template": "goto", "outcome": "unknown"}, 1},
		{"crew_fleet_task_failures_total", map[string]string{"template": "mine_shaft", "reason": "missing_item"}, 1},
		{"crew_fleet_unit_last_done_timestamp_seconds", map[string]string{"unit": "crew-01"}, 1_700_000_000},
	} {
		if got := value(t, f, c.name, c.l); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.l, got, c.want)
		}
	}
}

func TestIdlePollsAreCountedNotCountedAsWork(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{
		born("crew-03", "task_done", "haul", 400*time.Millisecond, ""),
		born("crew-03", "task_done", "haul", 2*time.Second, ""),
		born("crew-03", "task_done", "haul", 9*time.Second, ""),
		// A quick goto did something; only idle-eligible templates fold.
		born("crew-03", "task_done", "goto", 500*time.Millisecond, ""),
		// An unknown duration is never idle.
		born("crew-03", "task_done", "haul", 0, ""),
	})
	idle := map[string]string{"unit": "crew-03", "template": "haul", "outcome": "idle"}
	done := map[string]string{"unit": "crew-03", "template": "haul", "outcome": "done"}
	if got := value(t, f, "crew_fleet_tasks_finished_total", idle); got != 2 {
		t.Errorf("idle haul polls = %v, want 2", got)
	}
	if got := value(t, f, "crew_fleet_tasks_finished_total", done); got != 2 {
		t.Errorf("done hauls = %v, want 2 (the 9 s haul and the one of unknown length)", got)
	}
	if got := value(t, f, "crew_fleet_tasks_finished_total", map[string]string{"unit": "crew-03", "template": "goto", "outcome": "done"}); got != 1 {
		t.Errorf("a quick goto must count as done, got %v", got)
	}
	// Idle polls stay out of the duration histogram, so it is not flooded
	// with sub-two-second no-ops; the unknown-length haul has no duration.
	h := find(families(t, f)["crew_fleet_task_duration_seconds"], map[string]string{"template": "haul", "outcome": "done"})
	if h == nil || h.Histogram.GetSampleCount() != 1 {
		t.Errorf("haul duration histogram = %v, want one sample", h)
	}
}

func TestFailureReasonsAreClassified(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{
		born("crew-04", "task_failed", "gather_and_deposit", time.Second, "no axe in inventory"), // not in the roster
		born("crew-01", "task_failed", "gather_and_deposit", time.Second, "no axe in inventory"),
		born("crew-01", "task_failed", "gather_and_deposit", time.Second, "no pickaxe in inventory"),
		born("crew-01", "task_failed", "gather_and_deposit", time.Second, "visit took too long"),
		born("crew-01", "task_failed", "gather_and_deposit", time.Second, "something nobody has seen before"),
	})
	for reason, want := range map[string]float64{"missing_item": 2, "timeout": 1, "other": 1, "no_path": 0} {
		got := value(t, f, "crew_fleet_task_failures_total", map[string]string{"template": "gather_and_deposit", "reason": reason})
		if got != want {
			t.Errorf("reason %s = %v, want %v", reason, got, want)
		}
	}
}

func TestDeathsAndStallsAreCountedPerUnit(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{
		born("crew-02", "died", "", 0, ""),
		born("crew-02", "died", "", 0, ""),
		born("crew-01", "stuck", "haul", 0, ""),
	})
	if got := value(t, f, "crew_fleet_unit_deaths_total", map[string]string{"unit": "crew-02"}); got != 2 {
		t.Errorf("deaths = %v", got)
	}
	if got := value(t, f, "crew_fleet_unit_stuck_total", map[string]string{"unit": "crew-01"}); got != 1 {
		t.Errorf("stuck = %v", got)
	}
}

func TestUnitsExistBeforeAnythingHappens(t *testing.T) {
	f := New(roster3)
	mfs := families(t, f)
	for _, name := range []string{"crew_fleet_unit_deaths_total", "crew_fleet_unit_stuck_total"} {
		if n := len(mfs[name].GetMetric()); n != len(roster3) {
			t.Errorf("%s has %d series, want one per unit", name, n)
		}
	}
	for _, name := range []string{"crew_fleet_unit_state", "crew_fleet_unit_state_seconds_total"} {
		if n := len(mfs[name].GetMetric()); n != len(roster3)*len(States) {
			t.Errorf("%s has %d series, want %d", name, n, len(roster3)*len(States))
		}
	}
}

func poll(units ...string) []telemetry.UnitState {
	out := make([]telemetry.UnitState, len(units))
	for i, s := range units {
		out[i] = telemetry.UnitState{ID: roster3[i], State: s}
	}
	return out
}

func TestStatesPartitionTheFleetAndTimeAccrues(t *testing.T) {
	f := New(roster3)
	t0 := time.Unix(1_700_000_000, 0)
	f.ObservePoll(t0, poll("working", "idle", "offline"))
	f.ObservePoll(t0.Add(time.Second), poll("working", "stuck", "offline"))
	f.ObservePoll(t0.Add(3*time.Second), poll("dead", "stuck", "idle"))

	want := map[string]float64{"working": 0, "idle": 1, "stuck": 1, "dead": 1, "offline": 0}
	var sum float64
	for s, n := range want {
		got := value(t, f, "crew_fleet_units", map[string]string{"state": s})
		sum += got
		if got != n {
			t.Errorf("units{%s} = %v, want %v", s, got, n)
		}
	}
	if sum != float64(len(roster3)) {
		t.Errorf("states sum to %v, want the roster size", sum)
	}
	if got := value(t, f, "crew_fleet_units_online", nil); got != 3 {
		t.Errorf("online = %v, want 3 (dead counts as connected)", got)
	}
	if got := value(t, f, "crew_fleet_unit_state", map[string]string{"unit": "crew-01", "state": "dead"}); got != 1 {
		t.Errorf("crew-01 dead gauge = %v", got)
	}
	if got := value(t, f, "crew_fleet_unit_state", map[string]string{"unit": "crew-01", "state": "working"}); got != 0 {
		t.Errorf("crew-01 working gauge = %v, want cleared", got)
	}
	// The first poll has nothing before it to measure from; each later poll
	// credits the elapsed time to the state the unit is in now.
	for l, w := range map[[2]string]float64{
		{"crew-01", "working"}: 1, {"crew-01", "dead"}: 2,
		{"crew-02", "idle"}: 0, {"crew-02", "stuck"}: 3,
		{"crew-03", "offline"}: 1, {"crew-03", "idle"}: 2,
	} {
		if got := value(t, f, "crew_fleet_unit_state_seconds_total", map[string]string{"unit": l[0], "state": l[1]}); got != w {
			t.Errorf("seconds %v = %v, want %v", l, got, w)
		}
	}
}

func TestAStalledPollLoopIsNotCreditedInFull(t *testing.T) {
	f := New(roster3)
	t0 := time.Unix(1_700_000_000, 0)
	f.ObservePoll(t0, poll("idle", "idle", "idle"))
	f.ObservePoll(t0.Add(time.Hour), poll("idle", "idle", "idle"))
	got := value(t, f, "crew_fleet_unit_state_seconds_total", map[string]string{"unit": "crew-01", "state": "idle"})
	if got != maxTickGap.Seconds() {
		t.Fatalf("idle seconds = %v, want the gap capped at %v", got, maxTickGap.Seconds())
	}
	// A clock that stepped back adds nothing rather than going negative.
	f.ObservePoll(t0, poll("idle", "idle", "idle"))
	if got := value(t, f, "crew_fleet_unit_state_seconds_total", map[string]string{"unit": "crew-01", "state": "idle"}); got != maxTickGap.Seconds() {
		t.Fatalf("idle seconds after a backwards clock = %v", got)
	}
}

func TestLabelSetIsClosed(t *testing.T) {
	f := New(roster3)
	hostile := []string{"", "x", strings.Repeat("y", 500), "crew-99", "a\"b\nc", "💥"}
	var batch []telemetry.Born
	for i, h := range hostile {
		for _, kind := range []string{"task_started", "task_done", "task_failed", "task_cancelled", "task_ended", "died", "stuck", "online", "low_health"} {
			batch = append(batch,
				born(roster3[i%len(roster3)], kind, h, time.Duration(i+1)*time.Second, h),
				born(h, kind, h, time.Duration(i+1)*time.Second, h))
		}
	}
	f.Observe(batch)
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{{ID: "crew-01", State: "weird"}, {ID: "crew-99", State: "idle"}})
	f.ObservePoll(time.Unix(2, 0), []telemetry.UnitState{{ID: "crew-01", State: "weird"}, {ID: "crew-99", State: "idle"}})

	allowed := map[string][]string{
		"world":    {roster.DefaultWorld},
		"unit":     roster3,
		"template": append(slices.Clone(Templates), TemplateOther),
		"class":    gather.Classes,
		"reason":   Reasons,
		"outcome":  Outcomes,
		"state":    States,
		"phase":    append(slices.Clone(DayPhases), PhaseUnknown),
	}
	series := 0
	for name, mf := range families(t, f) {
		if !strings.HasPrefix(name, "crew_fleet_") {
			t.Errorf("%s is outside the crew_fleet_ namespace", name)
		}
		for _, m := range mf.GetMetric() {
			series++
			for k, v := range labelsOf(m) {
				if name == "crew_fleet_task_duration_seconds" && k == "outcome" && v != OutcomeDone && v != OutcomeFailed {
					t.Errorf("%s has outcome %q", name, v)
				}
				set, ok := allowed[k]
				if !ok {
					t.Errorf("%s has unexpected label %q", name, k)
					continue
				}
				if !slices.Contains(set, v) {
					t.Errorf("%s{%s=%q} is outside the closed set", name, k, v)
				}
			}
		}
	}
	if series > maxSeries(len(roster3), 1) {
		t.Errorf("%d series for %d units, over the bound %d", series, len(roster3), maxSeries(len(roster3), 1))
	}
}

// maxSeries is the worst case the label sets allow for n units in w worlds,
// counting each histogram series as its buckets plus sum and count. It is
// what the "bounded cardinality" claim comes to. A unit is in one world, so
// the series that carry the unit do not grow with w; the fleet-wide ones do.
func maxSeries(n, w int) int {
	t, o, r, s := len(Templates)+1, len(Outcomes), len(Reasons), len(States)
	hist := t * 2 * (len(durationBuckets) + 3)
	// Per unit: last done, deaths, stuck, health, hunger, tool wear, dimension
	// and corrections, the three fight counters, the two state series over
	// every state, and the gathered-item classes.
	perUnit := n*t + n*t*o + 2*n*s + 11*n + n*len(gather.Classes)
	perWorld := t*r + hist + s + 1 + len(DayPhases) + 1 + 3*2 // the last term is the skipped position samples
	return perUnit + w*perWorld
}

func TestEveryNameInTheCatalogueIsExported(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{
		born("crew-01", "task_started", "haul", 0, ""),
		born("crew-01", "task_done", "haul", 5*time.Second, ""),
	})
	f.ObservePoll(time.Unix(1, 0), poll("idle", "idle", "idle"))
	mfs := families(t, f)
	for _, name := range []string{
		"crew_fleet_tasks_started_total", "crew_fleet_tasks_finished_total",
		"crew_fleet_task_duration_seconds", "crew_fleet_unit_last_done_timestamp_seconds",
		"crew_fleet_unit_deaths_total", "crew_fleet_unit_stuck_total", "crew_fleet_units",
		"crew_fleet_units_online", "crew_fleet_unit_state", "crew_fleet_unit_state_seconds_total",
	} {
		if mfs[name] == nil {
			t.Errorf("%s is not exported", name)
		}
	}
	for name, mf := range mfs {
		if mf.GetHelp() == "" {
			t.Errorf("%s has no help text", name)
		}
	}
}

func TestHandlerServesPrometheusText(t *testing.T) {
	f := New(roster3)
	f.Observe([]telemetry.Born{born("crew-01", "task_done", "haul", 5*time.Second, "")})
	rec := httptest.NewRecorder()
	f.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("status %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{
		"# HELP crew_fleet_tasks_finished_total",
		`crew_fleet_tasks_finished_total{outcome="done",template="haul",unit="crew-01",world="crew-lab"} 1`,
		"# TYPE crew_fleet_task_duration_seconds histogram",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
	// Only the fleet's own series: nothing a dependency registers by itself.
	if strings.Contains(body, "go_goroutines") {
		t.Error("the process default registry leaked into /metrics")
	}
}

// fakeUnit stands in for a crew unit's /v1/state, like the telemetry tests'.
type fakeUnit struct {
	mu   sync.Mutex
	body string
}

func (f *fakeUnit) set(s string) { f.mu.Lock(); f.body = s; f.mu.Unlock() }

func (f *fakeUnit) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = w.Write([]byte(f.body))
}

func stateBody(current, recent string) string {
	return fmt.Sprintf(`{"state":{"dead":false,"position":[0,64,0],"position_known":true},"tasks":{"current":%s,"recent":%s}}`, current, recent)
}

func TestFromAPollerEndToEnd(t *testing.T) {
	unit := &fakeUnit{}
	srv := httptest.NewServer(unit)
	defer srv.Close()
	r, err := roster.Parse(fmt.Sprintf(`[{"id":"crew-01","name":"Ada","url":%q}]`, srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	f := New([]string{"crew-01"})
	p := telemetry.NewPoller(r, &http.Client{}, 20*time.Millisecond)
	p.OnEvents = f.Observe
	p.OnPoll = f.ObservePoll

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	wait := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if cond() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	state := func(s string) bool {
		return value(t, f, "crew_fleet_unit_state", map[string]string{"unit": "crew-01", "state": s}) == 1
	}

	unit.set(stateBody("null", "[]"))
	wait("idle", func() bool { return state("idle") })

	unit.set(stateBody(`{"id":"t1","template":"gather_and_deposit","state":"running","progress":1}`, "[]"))
	wait("working", func() bool { return state("working") })
	wait("the start", func() bool {
		return value(t, f, "crew_fleet_tasks_started_total", map[string]string{"unit": "crew-01", "template": "gather_and_deposit"}) == 1
	})

	unit.set(stateBody("null", `[{"id":"t1","state":"failed","reason":"no axe in inventory","created":"2026-10-24T10:00:00Z","updated":"2026-10-24T10:00:12Z"}]`))
	wait("the failure", func() bool {
		return value(t, f, "crew_fleet_task_failures_total", map[string]string{"template": "gather_and_deposit", "reason": "missing_item"}) == 1
	})
	h := find(families(t, f)["crew_fleet_task_duration_seconds"], map[string]string{"template": "gather_and_deposit", "outcome": "failed"})
	if h == nil || math.Abs(h.Histogram.GetSampleSum()-12) > 1e-9 {
		t.Fatalf("failed duration = %v, want one 12 s sample", h)
	}

	srv.Close()
	wait("offline", func() bool { return state("offline") })
}

func TestVitalsGaugesFollowReadingsAndVanishWhenUnknown(t *testing.T) {
	f := New(roster3)
	hp, food := float32(14), float32(0)
	at := time.Unix(1_700_000_000, 0)
	f.ObservePoll(at, []telemetry.UnitState{
		{ID: roster3[0], State: "working", Health: &hp, Hunger: &food},
		{ID: roster3[1], State: "offline"},
		{ID: "crew-99", State: "idle", Health: &hp},
	})
	fam := families(t, f)
	if got := value(t, f, "crew_fleet_unit_health", map[string]string{"unit": roster3[0]}); got != 14 {
		t.Fatalf("health = %v, want 14", got)
	}
	if find(fam["crew_fleet_unit_hunger"], map[string]string{"unit": roster3[0]}) == nil {
		t.Fatal("a hunger of zero is a reading and must stay exported")
	}
	for _, name := range []string{"crew_fleet_unit_health", "crew_fleet_unit_hunger"} {
		for _, u := range []string{roster3[1], "crew-99"} {
			if mf := fam[name]; mf != nil && find(mf, map[string]string{"unit": u}) != nil {
				t.Fatalf("%s has a series for %s, which reported nothing or is off the roster", name, u)
			}
		}
	}

	f.ObservePoll(at.Add(time.Second), []telemetry.UnitState{{ID: roster3[0], State: "offline"}})
	if mf := families(t, f)["crew_fleet_unit_health"]; mf != nil && find(mf, map[string]string{"unit": roster3[0]}) != nil {
		t.Fatal("health still exported after the unit stopped reporting it")
	}
}

func TestToolDurabilityGaugeFollowsTheHeldItemAndVanishesWhenUnknown(t *testing.T) {
	f := New(roster3)
	worn, fresh := 7, 0
	at := time.Unix(1_700_000_000, 0)
	f.ObservePoll(at, []telemetry.UnitState{
		{ID: roster3[0], State: "working", ToolDurability: &worn},
		{ID: roster3[1], State: "idle", ToolDurability: &fresh},
		{ID: roster3[2], State: "idle"},
		{ID: "crew-99", State: "idle", ToolDurability: &worn},
	})
	const name = "crew_fleet_unit_tool_durability_pct"
	if got := value(t, f, name, map[string]string{"unit": roster3[0]}); got != 7 {
		t.Fatalf("durability = %v, want 7", got)
	}
	fam := families(t, f)
	if find(fam[name], map[string]string{"unit": roster3[1]}) == nil {
		t.Fatal("a tool with nothing left is a reading and must stay exported")
	}
	for _, u := range []string{roster3[2], "crew-99"} {
		if find(fam[name], map[string]string{"unit": u}) != nil {
			t.Fatalf("series for %s, which holds nothing wearable or is off the roster", u)
		}
	}

	f.ObservePoll(at.Add(time.Second), []telemetry.UnitState{{ID: roster3[0], State: "working"}})
	if mf := families(t, f)[name]; mf != nil && find(mf, map[string]string{"unit": roster3[0]}) != nil {
		t.Fatal("durability still exported after the unit put the tool away")
	}
}

func TestDeathsAreCountedByTheDayPhaseTheyHappenedIn(t *testing.T) {
	f := New(roster3)
	death := func(phase string) telemetry.Born {
		return telemetry.Born{Event: telemetry.Event{Unit: roster3[0], Kind: "died", At: time.Unix(1_700_000_000, 0), DayPhase: phase}}
	}
	f.Observe([]telemetry.Born{
		death("night"),
		death("night"),
		death("day"),
		death(""),
		death("<script>"),
		{Event: telemetry.Event{Unit: "crew-99", Kind: "died", DayPhase: "dawn"}},
	})
	const name = "crew_fleet_deaths_by_day_phase_total"
	for phase, want := range map[string]float64{"night": 2, "day": 1, "unknown": 2, "dawn": 0, "dusk": 0} {
		if got := value(t, f, name, map[string]string{"phase": phase}); got != want {
			t.Errorf("%s{phase=%s} = %v, want %v", name, phase, got, want)
		}
	}
	if n := len(families(t, f)[name].Metric); n != 5 {
		t.Errorf("%d series, want exactly the five phases", n)
	}
}

func fightPoll(f *Fleet, at int, unit string, t *telemetry.FightTotals) {
	f.ObservePoll(time.Unix(int64(1_700_000_000+at), 0), []telemetry.UnitState{{ID: unit, State: "working", Fight: t}})
}

func TestFightCountersGrowByPollDeltasAndRebaselineOnRestart(t *testing.T) {
	f := New(roster3)
	u := roster3[0]
	get := func(name string) float64 { return value(t, f, name, map[string]string{"unit": u}) }
	want := func(swings, hits, damage float64) {
		t.Helper()
		for name, w := range map[string]float64{
			"crew_fleet_unit_swings_total": swings, "crew_fleet_unit_hits_landed_total": hits, "crew_fleet_unit_damage_taken_total": damage,
		} {
			if got := get(name); got != w {
				t.Errorf("%s = %v, want %v", name, got, w)
			}
		}
	}

	// A unit that has fought for hours before crew-control looked adds
	// nothing for that history.
	fightPoll(f, 0, u, &telemetry.FightTotals{Swings: 5000, Hits: 3000, Damage: 900.5})
	want(0, 0, 0)

	fightPoll(f, 1, u, &telemetry.FightTotals{Swings: 5004, Hits: 3001, Damage: 902})
	want(4, 1, 1.5)
	fightPoll(f, 2, u, &telemetry.FightTotals{Swings: 5004, Hits: 3001, Damage: 902})
	want(4, 1, 1.5)

	// A restart makes the totals go down: that poll adds nothing, and growth
	// resumes from the new baseline.
	fightPoll(f, 3, u, &telemetry.FightTotals{Swings: 2, Hits: 1, Damage: 0.5})
	want(4, 1, 1.5)
	fightPoll(f, 4, u, &telemetry.FightTotals{Swings: 9, Hits: 3, Damage: 4})
	want(11, 3, 5)

	// One total going down is a restart even if the others grew.
	fightPoll(f, 5, u, &telemetry.FightTotals{Swings: 20, Hits: 2, Damage: 9})
	want(11, 3, 5)

	// A gap (offline, or an older unit) drops the baseline instead of
	// reading the return as a reset to zero or as a jump.
	fightPoll(f, 6, u, nil)
	fightPoll(f, 7, u, &telemetry.FightTotals{Swings: 500, Hits: 400, Damage: 99})
	want(11, 3, 5)
	fightPoll(f, 8, u, &telemetry.FightTotals{Swings: 501, Hits: 400, Damage: 99})
	want(12, 3, 5)
}

func TestFightCountersExistForEveryUnitAndIgnoreStrangers(t *testing.T) {
	f := New(roster3)
	fam := families(t, f)
	for _, name := range []string{"crew_fleet_unit_swings_total", "crew_fleet_unit_hits_landed_total", "crew_fleet_unit_damage_taken_total"} {
		for _, u := range roster3 {
			if find(fam[name], map[string]string{"unit": u}) == nil {
				t.Errorf("%s has no series for %s before any fight", name, u)
			}
		}
	}
	fightPoll(f, 0, "crew-99", &telemetry.FightTotals{Swings: 1})
	fightPoll(f, 1, "crew-99", &telemetry.FightTotals{Swings: 9})
	for _, name := range []string{"crew_fleet_unit_swings_total"} {
		if find(families(t, f)[name], map[string]string{"unit": "crew-99"}) != nil {
			t.Errorf("%s grew a series for a unit off the roster", name)
		}
	}
}

func worldsFleet() *Fleet {
	return New([]string{"crew-01", "crew-02", "crew-03"}, WithWorlds(map[string]string{"crew-03": "fwb"}))
}

func TestEveryFleetSeriesCarriesItsUnitsWorld(t *testing.T) {
	f := worldsFleet()
	f.Observe([]telemetry.Born{
		born("crew-01", "task_started", "haul", 0, ""),
		born("crew-01", "task_done", "gather_and_deposit", 9*time.Second, ""),
		born("crew-03", "task_done", "gather_and_deposit", 9*time.Second, ""),
		born("crew-03", "task_failed", "mine_shaft", 5*time.Second, "no pickaxe in inventory"),
		born("crew-03", "stuck", "", 0, ""),
		{Event: telemetry.Event{Unit: "crew-03", Kind: "died", DayPhase: "night"}},
	})
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{
		{ID: "crew-01", World: "crew-lab", State: "working"}, {ID: "crew-02", State: "idle"}, {ID: "crew-03", State: "offline"},
	})
	for name, mf := range families(t, f) {
		if strings.HasPrefix(name, "crew_event_store_") {
			continue
		}
		for _, m := range mf.GetMetric() {
			l := labelsOf(m)
			if l["world"] != "crew-lab" && l["world"] != "fwb" {
				t.Errorf("%s%v has no roster world", name, l)
			}
			if u, ok := l["unit"]; ok && (u == "crew-03") != (l["world"] == "fwb") {
				t.Errorf("%s%v puts the unit in the wrong world", name, l)
			}
		}
	}
	for _, c := range []struct {
		name string
		l    map[string]string
		want float64
	}{
		{"crew_fleet_tasks_finished_total", map[string]string{"world": "fwb", "unit": "crew-03", "template": "gather_and_deposit", "outcome": "done"}, 1},
		{"crew_fleet_tasks_finished_total", map[string]string{"world": "crew-lab", "unit": "crew-01", "template": "gather_and_deposit", "outcome": "done"}, 1},
		{"crew_fleet_task_failures_total", map[string]string{"world": "fwb", "template": "mine_shaft", "reason": "missing_item"}, 1},
		{"crew_fleet_task_failures_total", map[string]string{"world": "crew-lab", "template": "mine_shaft", "reason": "missing_item"}, 0},
		{"crew_fleet_deaths_by_day_phase_total", map[string]string{"world": "fwb", "phase": "night"}, 1},
		{"crew_fleet_unit_deaths_total", map[string]string{"world": "fwb", "unit": "crew-03"}, 1},
		{"crew_fleet_unit_stuck_total", map[string]string{"world": "fwb", "unit": "crew-03"}, 1},
		{"crew_fleet_units", map[string]string{"world": "crew-lab", "state": "working"}, 1},
		{"crew_fleet_units", map[string]string{"world": "crew-lab", "state": "idle"}, 1},
		{"crew_fleet_units", map[string]string{"world": "fwb", "state": "offline"}, 1},
		{"crew_fleet_units_online", map[string]string{"world": "crew-lab"}, 2},
		{"crew_fleet_units_online", map[string]string{"world": "fwb"}, 0},
	} {
		if got := value(t, f, c.name, c.l); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.l, got, c.want)
		}
	}
	if mf := families(t, f)["crew_fleet_task_duration_seconds"]; find(mf, map[string]string{"world": "fwb", "template": "gather_and_deposit", "outcome": "done"}) == nil {
		t.Error("the duration histogram has no fwb series")
	}
}

func TestUnitDimensionGaugeFollowsTheClosedNamesAndClearsWhenUnknown(t *testing.T) {
	f := New(roster3)
	dim := func(unit string) float64 {
		return value(t, f, "crew_fleet_unit_dimension", map[string]string{"unit": unit})
	}
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{
		{ID: "crew-01", State: "idle", Dim: "overworld"},
		{ID: "crew-02", State: "idle", Dim: "end"},
		{ID: "crew-03", State: "idle", Dim: "something_new"},
	})
	if dim("crew-01") != 0 || dim("crew-02") != 2 || dim("crew-03") != 3 {
		t.Errorf("gauge = %v %v %v, want 0 2 3 (an unlisted name reads as other)", dim("crew-01"), dim("crew-02"), dim("crew-03"))
	}
	f.ObservePoll(time.Unix(2, 0), []telemetry.UnitState{{ID: "crew-01", State: "offline"}, {ID: "crew-02", State: "idle", Dim: "nether"}, {ID: "crew-03", State: "idle"}})
	mf := families(t, f)["crew_fleet_unit_dimension"]
	if find(mf, map[string]string{"unit": "crew-01"}) != nil || find(mf, map[string]string{"unit": "crew-03"}) != nil {
		t.Error("a unit with no known dimension kept its last reading, which would read as the overworld")
	}
	if dim("crew-02") != 1 {
		t.Errorf("nether = %v, want 1", dim("crew-02"))
	}
}

func TestDroppedPositionSamplesAreCountedByWorldDimensionAndStore(t *testing.T) {
	f := worldsFleet()
	n := telemetry.Position{ID: "crew-01", Dim: 1}
	f.PositionDropped(StoreHeat, n)
	f.PositionDropped(StoreHeat, n)
	f.PositionDropped(StoreReplay, telemetry.Position{ID: "crew-03", Dim: 2})
	f.PositionDropped(StoreReplay, telemetry.Position{ID: "crew-03", Dim: 77})
	// Not dropped, not rostered and not a store: none may add a series.
	f.PositionDropped(StoreHeat, telemetry.Position{ID: "crew-01", Dim: 0})
	f.PositionDropped(StoreHeat, telemetry.Position{ID: "crew-99", Dim: 1})
	f.PositionDropped("elsewhere", n)
	name := "crew_fleet_position_samples_dropped_total"
	for _, c := range []struct {
		l    map[string]string
		want float64
	}{
		{map[string]string{"world": "crew-lab", "dim": "nether", "store": "heat"}, 2},
		{map[string]string{"world": "fwb", "dim": "end", "store": "replay"}, 1},
		{map[string]string{"world": "fwb", "dim": "other", "store": "replay"}, 1},
	} {
		if got := value(t, f, name, c.l); got != c.want {
			t.Errorf("%s%v = %v, want %v", name, c.l, got, c.want)
		}
	}
	if n := len(families(t, f)[name].Metric); n != 3 {
		t.Errorf("%d dropped series, want 3", n)
	}
}

func TestWorstCaseSeriesGrowsByTheFleetWideSeriesPerWorld(t *testing.T) {
	if maxSeries(20, 2)-maxSeries(20, 1) != maxSeries(0, 1) {
		t.Error("a second world must add only the series that carry no unit")
	}
}

func TestCorrectionCounterGrowsByPollDeltasAndRebaselinesOnRestartOrGap(t *testing.T) {
	f := New(roster3)
	u := roster3[0]
	n := func(v uint64) *uint64 { return &v }
	got := func() float64 {
		return value(t, f, "crew_fleet_unit_corrections_total", map[string]string{"unit": u})
	}
	poll := func(sec int64, c *uint64) {
		f.ObservePoll(time.Unix(sec, 0), []telemetry.UnitState{{ID: u, State: "working", Corrections: c}})
	}

	// History from before crew-control looked adds nothing.
	poll(0, n(900))
	if got() != 0 {
		t.Fatalf("a first reading counted %v", got())
	}
	poll(1, n(905))
	poll(2, n(905))
	if got() != 5 {
		t.Fatalf("growth = %v, want 5", got())
	}
	// A restart makes the count go down: nothing is added for that poll.
	poll(3, n(2))
	poll(4, n(4))
	if got() != 7 {
		t.Fatalf("after a restart = %v, want 7", got())
	}
	// A gap, offline or an older unit, drops the baseline.
	poll(5, nil)
	poll(6, n(1000))
	if got() != 7 {
		t.Fatalf("a count after a gap was read as growth: %v", got())
	}
	poll(7, n(1003))
	if got() != 10 {
		t.Fatalf("growth after the new baseline = %v, want 10", got())
	}
}

func TestCorrectionCounterExistsForEveryUnitAndIgnoresStrangers(t *testing.T) {
	f := worldsFleet()
	name := "crew_fleet_unit_corrections_total"
	fam := families(t, f)
	for unit, world := range map[string]string{"crew-01": "crew-lab", "crew-02": "crew-lab", "crew-03": "fwb"} {
		if find(fam[name], map[string]string{"world": world, "unit": unit}) == nil {
			t.Errorf("%s{%s,%s} is not exported from start", name, world, unit)
		}
	}
	c := uint64(5)
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{{ID: "crew-99", State: "idle", Corrections: &c}})
	c = 50
	f.ObservePoll(time.Unix(2, 0), []telemetry.UnitState{{ID: "crew-99", State: "idle", Corrections: &c}})
	if find(families(t, f)[name], map[string]string{"unit": "crew-99"}) != nil {
		t.Error("a unit outside the roster got a series")
	}
}

func TestGatheredItemsAreCountedByWorldUnitAndClass(t *testing.T) {
	f := worldsFleet()
	f.Gathered("crew-01", map[string]int{"wood": 4, "stone": 2})
	f.Gathered("crew-01", map[string]int{"wood": 1})
	f.Gathered("crew-03", map[string]int{"ore": 3})
	// A class the table does not know, a non-positive count and a stranger.
	f.Gathered("crew-02", map[string]int{"vibes": 5, "dirt": 0, "crop": -3})
	f.Gathered("crew-99", map[string]int{"wood": 9})
	name := "crew_fleet_gathered_items_total"
	for _, c := range []struct {
		l    map[string]string
		want float64
	}{
		{map[string]string{"world": "crew-lab", "unit": "crew-01", "class": "wood"}, 5},
		{map[string]string{"world": "crew-lab", "unit": "crew-01", "class": "stone"}, 2},
		{map[string]string{"world": "fwb", "unit": "crew-03", "class": "ore"}, 3},
		{map[string]string{"world": "crew-lab", "unit": "crew-02", "class": "other"}, 5},
		{map[string]string{"world": "crew-lab", "unit": "crew-02", "class": "dirt"}, 0},
		{map[string]string{"world": "crew-lab", "unit": "crew-02", "class": "crop"}, 0},
	} {
		if got := value(t, f, name, c.l); got != c.want {
			t.Errorf("%s%v = %v, want %v", name, c.l, got, c.want)
		}
	}
	fam := families(t, f)[name]
	if find(fam, map[string]string{"unit": "crew-99", "class": "wood"}) != nil {
		t.Error("a unit outside the roster got a series")
	}
	// Every class exists from the start for every unit, so rate() sees the first pickup.
	if want := 3 * len(gather.Classes); len(fam.Metric) != want {
		t.Errorf("%d gathered series, want %d (3 units x %d classes)", len(fam.Metric), want, len(gather.Classes))
	}
}

func TestSetRosterAddsAndRemovesSeries(t *testing.T) {
	f := New([]string{"crew-01", "crew-02"})
	f.ObservePoll(time.Unix(1, 0), []telemetry.UnitState{{ID: "crew-01", State: "idle"}, {ID: "crew-02", State: "idle"}})
	f.SetRoster([]roster.Unit{{ID: "crew-02", World: roster.DefaultWorld}, {ID: "crew-03", World: roster.DefaultWorld}})
	rec := httptest.NewRecorder()
	f.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if strings.Contains(body, `unit="crew-01"`) {
		t.Error("a removed unit still has series")
	}
	for _, id := range []string{"crew-02", "crew-03"} {
		if !strings.Contains(body, `unit="`+id+`"`) {
			t.Errorf("%s has no series", id)
		}
	}
}
