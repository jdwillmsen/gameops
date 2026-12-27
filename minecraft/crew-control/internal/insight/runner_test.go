package insight

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

func stored(unit string, at time.Time, kind, reason string) events.Event {
	p, _ := json.Marshal(map[string]string{"reason_code": reason})
	return events.Event{Unit: unit, At: at, Kind: kind, Severity: events.SevInfo, Payload: p}
}

// An hour shaped like the one that motivated the rules, built synthetically:
// four dead units, eight workers and two haulers, then a server restart that
// slows every worker at once and raises session errors.
func replayHour(t *testing.T) *events.Memory {
	t.Helper()
	m := events.NewMemory()
	var evs []events.Event
	for i := 0; i < 4; i++ {
		u := "dead-" + string(rune('a'+i))
		for k := 0; k < 120; k++ {
			evs = append(evs, stored(u, t0.Add(time.Duration(k)*30*time.Second), "task_failed", "no axe"))
		}
	}
	for i := 0; i < 8; i++ {
		u := "work-" + string(rune('a'+i))
		for k := 0; k < 28*4; k++ {
			evs = append(evs, stored(u, t0.Add(time.Duration(k)*15*time.Second), "task_done", ""))
		}
	}
	for i := 0; i < 2; i++ {
		u := "haul-" + string(rune('a'+i))
		for k := 0; k < 60*30; k++ {
			evs = append(evs, stored(u, t0.Add(time.Duration(k)*2*time.Second), "task_done", ""))
		}
	}
	for k := 0; k < 6; k++ {
		evs = append(evs, stored("work-a", t0.Add(28*time.Minute+time.Duration(k)*5*time.Second), "session_error", ""))
	}
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	return m
}

func countRules(l []Insight, state string) map[string]int {
	out := map[string]int{}
	for _, in := range l {
		if in.State == state {
			out[in.Rule]++
		}
	}
	return out
}

func TestReplayFlagsDeadUnitsThenCommonMode(t *testing.T) {
	store := replayHour(t)
	tr := NewTracker()
	r := NewRunner(store, tr)

	r.Now = func() time.Time { return t0.Add(5*time.Minute + time.Second) }
	r.Once(context.Background())
	got := countRules(tr.List(), StateFiring)
	if got[RuleZeroSuccess] != 4 || len(got) != 1 {
		t.Fatalf("at minute 5: %v, want only four R1", got)
	}
	for _, in := range tr.List() {
		if in.Unit[:4] != "dead" {
			t.Fatalf("insight on %s, only dead units should fire", in.Unit)
		}
	}

	r.Now = func() time.Time { return t0.Add(29*time.Minute + 30*time.Second) }
	r.Once(context.Background())
	got = countRules(tr.List(), StateFiring)
	if got[RuleCommonMode] != 1 || got[RuleThroughput] != 0 {
		t.Fatalf("at minute 29: %v, want one R4 and no per-unit R2", got)
	}
	for _, in := range tr.List() {
		if len(in.Unit) >= 4 && in.Unit[:4] == "haul" {
			t.Fatalf("hauler %s flagged", in.Unit)
		}
	}
}

type noGate struct{ signed bool }

func (g noGate) Operator(*http.Request) (auth.Operator, bool) {
	return auth.Operator{ID: "o"}, g.signed
}

func TestAPIHidesEvidenceFromAnonymous(t *testing.T) {
	tr := NewTracker()
	tr.Apply(t0, []Finding{{Rule: RuleZeroSuccess, Unit: "u", Severity: SevCrit, Evidence: []int64{7}, Detail: "d"}})
	for _, signed := range []bool{false, true} {
		mux := http.NewServeMux()
		NewAPI(tr).Mount(mux, noGate{signed})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/insights", nil))
		var out struct {
			Insights []struct {
				Evidence []int64 `json:"evidence"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Insights) != 1 {
			t.Fatalf("body %s err %v", rec.Body, err)
		}
		if (len(out.Insights[0].Evidence) == 1) != signed {
			t.Fatalf("signed=%v evidence=%v", signed, out.Insights[0].Evidence)
		}
	}
}

func TestLoadKeepsTheNewestWhenThePageCapBites(t *testing.T) {
	m := events.NewMemory()
	now := t0.Add(time.Hour)
	var evs []events.Event
	n := pageSize*maxPages + 500
	for i := 0; i < n; i++ {
		evs = append(evs, stored("u", now.Add(-lookback+time.Duration(i)*time.Millisecond), "task_done", ""))
	}
	_ = m.Append(context.Background(), evs)
	got, err := NewRunner(m, NewTracker()).load(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != pageSize*maxPages {
		t.Fatalf("len = %d, want the cap %d", len(got), pageSize*maxPages)
	}
	if !got[len(got)-1].At.Equal(now.Add(-lookback+time.Duration(n-1)*time.Millisecond)) || got[0].At.After(got[1].At) {
		t.Fatalf("want the newest event last in oldest-first order, got first %v last %v", got[0].At, got[len(got)-1].At)
	}
}

func TestAWorldInsightIsPublicButItsNumbersAreSignedInOnly(t *testing.T) {
	tr := NewTracker()
	tr.Apply(t0, []Finding{{Rule: RuleWorldDiverges, World: "fwb", Severity: SevWarn, Evidence: []int64{7}, Detail: "d", Attrs: map[string]any{"unit_hours": 3.5}}})
	for _, signed := range []bool{false, true} {
		mux := http.NewServeMux()
		NewAPI(tr).Mount(mux, noGate{signed})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/insights", nil))
		var out struct {
			Insights []struct {
				World string         `json:"world"`
				Unit  string         `json:"unit"`
				Fleet bool           `json:"fleet"`
				Attrs map[string]any `json:"attrs"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Insights) != 1 {
			t.Fatalf("body %s err %v", rec.Body, err)
		}
		in := out.Insights[0]
		if in.World != "fwb" || in.Unit != "" || in.Fleet {
			t.Errorf("signed=%v insight = %+v", signed, in)
		}
		if (in.Attrs != nil) != signed {
			t.Errorf("signed=%v attrs=%v", signed, in.Attrs)
		}
	}
}

func TestOncePassesTheRostersWorldsToR6(t *testing.T) {
	m := events.NewMemory()
	now := t0.Add(3 * time.Hour)
	worlds := map[string]string{}
	var evs []events.Event
	for w, rate := range map[string]int{"alpha": 40, "beta": 40, "gamma": 40, "delta": 4} {
		u := w + "-1"
		worlds[u] = w
		for i := 0; i < rate; i++ {
			e := stored(u, now.Add(-time.Hour).Add(time.Duration(i+1)*time.Hour/time.Duration(rate+2)), "task_done", "")
			e.Payload = []byte(`{"template":"gather_and_deposit"}`)
			evs = append(evs, e)
		}
	}
	if err := m.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	tr := NewTracker()
	r := NewRunner(m, tr)
	r.Now = func() time.Time { return now }
	r.Cfg.R6MinUnitHours = 0.9
	r.Worlds = func() map[string]string { return worlds }
	r.Once(context.Background())
	var got []string
	for _, in := range tr.List() {
		if in.Rule == RuleWorldDiverges && in.State == StateFiring {
			got = append(got, in.World)
		}
	}
	if len(got) != 1 || got[0] != "delta" {
		t.Fatalf("R6 insights = %v, want delta", got)
	}
}

func TestLongTaskOutlivingTheLookbackStaysFlagged(t *testing.T) {
	m := events.NewMemory()
	start := stored("slow", t0, "task_started", "")
	id := uuid.New()
	start.TaskID = &id
	start.Payload = json.RawMessage(`{"template":"goto"}`)
	_ = m.Append(context.Background(), []events.Event{start})
	r := NewRunner(m, NewTracker())
	now := t0
	r.Now = func() time.Time { return now }
	for now = t0.Add(time.Minute); now.Before(t0.Add(2 * time.Hour)); now = now.Add(time.Minute) {
		done := stored("other", now, "task_done", "")
		done.Payload = json.RawMessage(`{"template":"goto","duration_ms":10000}`)
		_ = m.Append(context.Background(), []events.Event{done})
		r.Once(context.Background())
	}
	if got := countRules(r.Tracker.List(), StateFiring); got[RuleLongTask] != 1 {
		t.Fatalf("firing = %v, want R3 after the start left the lookback", got)
	}
	end := stored("slow", now, "task_done", "")
	end.TaskID = &id
	_ = m.Append(context.Background(), []events.Event{end})
	now = now.Add(time.Second)
	r.Once(context.Background())
	if got := countRules(r.Tracker.List(), StateFiring); got[RuleLongTask] != 0 {
		t.Fatalf("firing = %v, want R3 resolved by the finish", got)
	}
}

// slowTask stores enough history for R3 to judge goto, then a start on unit
// "slow" whose end is never recorded, followed by after.
func slowTask(t *testing.T, id uuid.UUID, after ...events.Event) *events.Memory {
	t.Helper()
	var evs []events.Event
	for k := 0; k < DefaultConfig().MinSamples; k++ {
		done := stored("other", t0.Add(time.Duration(k)*time.Second), "task_done", "")
		done.Payload = json.RawMessage(`{"template":"goto","duration_ms":10000}`)
		evs = append(evs, done)
	}
	m := events.NewMemory()
	if err := m.Append(context.Background(), append(append(evs, started("slow", t0, id)), after...)); err != nil {
		t.Fatal(err)
	}
	return m
}

func started(unit string, at time.Time, id uuid.UUID) events.Event {
	e := stored(unit, at, "task_started", "")
	e.TaskID, e.Payload = &id, json.RawMessage(`{"template":"goto"}`)
	return e
}

// slowWarnings is what a controller that has just started says ten minutes
// after that task began.
func slowWarnings(m *events.Memory, report map[string]UnitNow) int {
	r := NewRunner(m, NewTracker())
	r.Now = func() time.Time { return t0.Add(10 * time.Minute) }
	if report != nil {
		r.Activity = func(context.Context) map[string]UnitNow { return report }
	}
	r.Once(context.Background())
	return countRules(r.Tracker.List(), StateFiring)[RuleLongTask]
}

func TestLaterStartOrOfflineEndsATaskWithNoEndEvent(t *testing.T) {
	later := t0.Add(9*time.Minute + 55*time.Second)
	for _, tc := range []struct {
		name  string
		after events.Event
		want  int
	}{
		{"same unit starts another", started("slow", later, uuid.New()), 0},
		{"same unit goes offline", stored("slow", later, "offline", ""), 0},
		{"another unit starts one", started("other", later, uuid.New()), 1},
		{"another unit goes offline", stored("other", later, "offline", ""), 1},
	} {
		if got := slowWarnings(slowTask(t, uuid.New(), tc.after), nil); got != tc.want {
			t.Errorf("%s: %d slow-task warnings, want %d", tc.name, got, tc.want)
		}
	}
}

func TestUnitsOwnReportSettlesATaskWithNoEndEvent(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		name string
		now  UnitNow
		want int
	}{
		{"idle", UnitNow{Online: true, Seen: t0}, 0},
		{"on a task whose start was missed", UnitNow{Online: true, Seen: t0, Task: uuid.NewString()}, 0},
		{"offline", UnitNow{Seen: t0}, 0},
		{"stopped or offline, and never polled", UnitNow{Gone: true}, 0},
	} {
		if got := slowWarnings(slowTask(t, id), map[string]UnitNow{"slow": tc.now}); got != tc.want {
			t.Errorf("%s: %d slow-task warnings, want %d", tc.name, got, tc.want)
		}
	}
}

func TestATaskStillRunningWarnsAfterARestart(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		name   string
		report map[string]UnitNow
	}{
		{"unit reports it", map[string]UnitNow{"slow": {Online: true, Task: id.String()}}},
		{"unit not polled yet", map[string]UnitNow{"slow": {}}},
	} {
		if got := slowWarnings(slowTask(t, id), tc.report); got != 1 {
			t.Errorf("%s: %d slow-task warnings, want 1", tc.name, got)
		}
	}
}

// The poller announces the running task again when a unit reconnects.
func TestATaskStartedAgainIsOpenOnce(t *testing.T) {
	start := unitlog.Event{ID: 1, Unit: "u", Task: "a", At: t0, Kind: unitlog.KindTaskStarted}
	again := start
	again.ID, again.At = 3, t0.Add(time.Minute)
	open, _ := Derive([]unitlog.Event{start, {ID: 2, Unit: "u", At: t0, Kind: unitlog.KindOffline}, again})
	if len(open) != 1 || open[0].StartID != 3 {
		t.Fatalf("open = %+v, want only the second start", open)
	}
}

func TestAReportDoesNotForgetATaskPastTheLookback(t *testing.T) {
	id := uuid.New()
	r := NewRunner(slowTask(t, id), NewTracker())
	now, running := t0, true
	r.Now = func() time.Time { return now }
	r.Activity = func(context.Context) map[string]UnitNow {
		u := UnitNow{Online: running, Seen: t0}
		if running {
			u.Task = id.String()
		}
		return map[string]UnitNow{"slow": u}
	}
	warnings := func() int {
		r.Once(context.Background())
		return countRules(r.Tracker.List(), StateFiring)[RuleLongTask]
	}
	now = t0.Add(10 * time.Minute)
	warnings()
	// Past the lookback the history is gone too, so give R3 a fresh one.
	now = t0.Add(lookback + time.Minute)
	var evs []events.Event
	for k := 0; k < r.Cfg.MinSamples; k++ {
		done := stored("other", now.Add(-time.Duration(k+1)*time.Second), "task_done", "")
		done.Payload = json.RawMessage(`{"template":"goto","duration_ms":10000}`)
		evs = append(evs, done)
	}
	if err := r.Store.Append(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	running = false
	if got := warnings(); got != 0 {
		t.Fatalf("%d slow-task warnings while the unit denies the task, want 0", got)
	}
	running = true
	if got := warnings(); got != 1 {
		t.Fatalf("%d slow-task warnings once the unit reports it again, want 1", got)
	}
}

// A unit taken out of the declaration leaves the status list, so nothing else
// ever says its task is over.
func TestATaskOfAUnitNoLongerDeclaredIsDropped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		worlds map[string]string
		want   int
	}{
		{"still declared", map[string]string{"slow": "alpha", "other": "alpha"}, 1},
		{"removed", map[string]string{"other": "alpha"}, 0},
		{"declaration not read", nil, 1},
		{"declaration empty", map[string]string{}, 1},
	} {
		id := uuid.New()
		m := slowTask(t, id)
		r := NewRunner(m, NewTracker())
		now := t0.Add(10 * time.Minute)
		declared := map[string]string{"slow": "alpha", "other": "alpha"}
		r.Now = func() time.Time { return now }
		r.Worlds = func() map[string]string { return declared }
		r.Once(context.Background())
		if got := countRules(r.Tracker.List(), StateFiring)[RuleLongTask]; got != 1 {
			t.Fatalf("%s: %d slow-task warnings before the change, want 1", tc.name, got)
		}
		declared = tc.worlds
		// Both while the start is still in the lookback and after it has left.
		for _, at := range []time.Duration{11 * time.Minute, 2 * time.Hour} {
			now = t0.Add(at)
			// R3 needs finishes inside the lookback to know what slow is.
			var evs []events.Event
			for k := 1; k <= DefaultConfig().MinSamples; k++ {
				done := stored("other", now.Add(-time.Duration(k)*time.Second), "task_done", "")
				done.Payload = json.RawMessage(`{"template":"goto","duration_ms":10000}`)
				evs = append(evs, done)
			}
			if err := m.Append(context.Background(), evs); err != nil {
				t.Fatal(err)
			}
			r.Once(context.Background())
			if got := countRules(r.Tracker.List(), StateFiring)[RuleLongTask]; got != tc.want {
				t.Errorf("%s at %s: %d slow-task warnings, want %d", tc.name, at, got, tc.want)
			}
		}
	}
}
