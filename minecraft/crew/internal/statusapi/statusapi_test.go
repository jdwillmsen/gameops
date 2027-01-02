package statusapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
)

type tasksFixed []task.Task

func (f tasksFixed) List() []task.Task { return f }

type fixed belief.Snapshot

func (f fixed) Snapshot() belief.Snapshot { return belief.Snapshot(f) }

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthzIsAlwaysOK(t *testing.T) {
	if rec := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d", rec.Code)
	}
}

func TestReadyzFollowsSpawn(t *testing.T) {
	if rec := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("unspawned readyz = %d, want 503", rec.Code)
	}
	if rec := get(t, Handler(fixed{Spawned: true}, "dev", Unit{}, nil), "/readyz"); rec.Code != http.StatusOK {
		t.Errorf("spawned readyz = %d, want 200", rec.Code)
	}
}

// A dead unit is connected and spawned but can do no work, and nothing else
// outside the process can tell.
func TestReadyzIsUnavailableWhileDead(t *testing.T) {
	if rec := get(t, Handler(fixed{Spawned: true, Dead: true}, "dev", Unit{}, nil), "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("dead readyz = %d, want 503", rec.Code)
	}
}

func TestReadyzAnswersForAUnitParkedOutOfTheWorld(t *testing.T) {
	for _, c := range []struct {
		name    string
		spawned bool
		phase   string
		want    int
	}{
		{"parked", false, drain.PhaseParked, http.StatusOK},
		{"still leaving", true, drain.PhaseParked, http.StatusOK},
		{"draining and out", false, drain.PhaseDraining, http.StatusServiceUnavailable},
		{"joining or lost", false, "", http.StatusServiceUnavailable},
	} {
		h := Handler(fixed{Spawned: c.spawned}, "dev", Unit{}, nil, WithPhase(func() string { return c.phase }))
		if rec := get(t, h, "/readyz"); rec.Code != c.want {
			t.Errorf("%s readyz = %d, want %d", c.name, rec.Code, c.want)
		}
	}
	dead := Handler(fixed{Spawned: true, Dead: true}, "dev", Unit{}, nil, WithPhase(func() string { return drain.PhaseParked }))
	if rec := get(t, dead, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("dead while leaving readyz = %d, want 503", rec.Code)
	}
}

func TestStateReturnsTheSnapshotAndVersion(t *testing.T) {
	rec := get(t, Handler(fixed{Spawned: true, Health: 20, HealthKnown: true}, "1.2.3", Unit{}, nil), "/v1/state")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("state = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var body struct {
		Version string          `json:"version"`
		State   belief.Snapshot `json:"state"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Version != "1.2.3" || !body.State.Spawned || body.State.Health != 20 {
		t.Errorf("body = %+v", body)
	}
}

func TestWritesAreRefused(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler(fixed{}, "dev", Unit{}, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/state", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /v1/state = %d, want 405", rec.Code)
	}
}

func TestMetricsServesTheProcessRegistry(t *testing.T) {
	rec := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/metrics")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Errorf("metrics = %d, body lacks go_goroutines", rec.Code)
	}
}

func TestStateCarriesTheRunningTaskAndTheLastFive(t *testing.T) {
	var all tasksFixed
	for i := 0; i < 7; i++ {
		all = append(all, task.Task{ID: string(rune('a' + i)), State: task.Done})
	}
	all[2] = task.Task{ID: "run", Template: "gather_and_deposit", State: task.Running, Skill: "mine", Item: "minecraft:log", Qty: 8, Progress: 3}
	all[6] = task.Task{ID: "bad", State: task.Failed, Reason: "no path"}

	rec := get(t, Handler(fixed{}, "dev", Unit{}, all), "/v1/state")
	var body struct {
		Tasks struct {
			Current *task.Task  `json:"current"`
			Recent  []task.Task `json:"recent"`
		} `json:"tasks"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if c := body.Tasks.Current; c == nil || c.ID != "run" || c.Progress != 3 || c.Qty != 8 || c.Skill != "mine" {
		t.Errorf("current = %+v", c)
	}
	var ids []string
	for _, r := range body.Tasks.Recent {
		ids = append(ids, r.ID)
	}
	if got := strings.Join(ids, ","); got != "bad,f,e,d,b" {
		t.Errorf("recent = %s, want the newest five without the running one", got)
	}
	if body.Tasks.Recent[0].Reason != "no path" {
		t.Errorf("failure reason lost: %+v", body.Tasks.Recent[0])
	}
}

func TestStateReportsNoTasksWithoutARunner(t *testing.T) {
	rec := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/v1/state")
	if got := strings.TrimSpace(rec.Body.String()); !strings.Contains(got, `"tasks":{"current":null,"recent":[]}`) {
		t.Errorf("body = %s", got)
	}
}

func TestStateCarriesTheCurrentSession(t *testing.T) {
	sid := sessionid.Begin()
	rec := get(t, Handler(fixed{}, "dev", Unit{ID: "crew-02", Name: "Basalt"}, nil), "/v1/state")
	var body struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.SessionID != sid {
		t.Errorf("session_id = %q, want %q", body.SessionID, sid)
	}
}

func TestStateNamesTheUnit(t *testing.T) {
	rec := get(t, Handler(fixed{}, "dev", Unit{ID: "crew-02", Name: "Basalt"}, nil), "/v1/state")
	var body struct {
		Version string `json:"version"`
		Unit    struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"unit"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Unit.ID != "crew-02" || body.Unit.Name != "Basalt" || body.Version != "dev" {
		t.Errorf("body = %+v", body)
	}
}

func TestStateCarriesTheUnitsRoleOnlyWhenItHasOne(t *testing.T) {
	with := get(t, Handler(fixed{}, "dev", Unit{ID: "crew-04", Name: "Dusty", Role: "mender"}, nil), "/v1/state").Body.String()
	if !strings.Contains(with, `"unit":{"id":"crew-04","name":"Dusty","role":"mender"}`) {
		t.Errorf("body = %s", with)
	}
	without := get(t, Handler(fixed{}, "dev", Unit{ID: "crew-04", Name: "Dusty"}, nil), "/v1/state").Body.String()
	if strings.Contains(without, `"role"`) {
		t.Errorf("a unit with no role reported one: %s", without)
	}
}

type fightFixed struct {
	s  life.FightSummary
	ok bool
}

func (f fightFixed) Stats() (life.FightSummary, bool) { return f.s, f.ok }

func TestStateCarriesAWarriorsFightCounts(t *testing.T) {
	fight := fightFixed{ok: true, s: life.FightSummary{
		Total:   life.FightStats{Swings: 12, HitsLanded: 7, DamageTaken: 9.5, Deaths: 1},
		Current: life.FightStats{Swings: 4, HitsLanded: 2, DamageTaken: 3},
	}}
	rec := get(t, Handler(fixed{}, "dev", Unit{}, nil, WithFight(fight)), "/v1/state")
	var body struct {
		Tasks struct {
			Fight *life.FightSummary `json:"fight"`
		} `json:"tasks"`
	}
	raw := rec.Body.String()
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body.Tasks.Fight == nil || !reflect.DeepEqual(*body.Tasks.Fight, fight.s) {
		t.Fatalf("fight = %+v, want %+v", body.Tasks.Fight, fight.s)
	}
	for _, key := range []string{`"swings":12`, `"hits_landed":7`, `"damage_taken":9.5`, `"deaths":1`} {
		if !strings.Contains(raw, key) {
			t.Errorf("body lacks %s: %s", key, raw)
		}
	}
}

func TestStateOmitsFightCountsForAUnitThatKeepsNone(t *testing.T) {
	for name, h := range map[string]http.Handler{
		"no source":     Handler(fixed{}, "dev", Unit{}, nil),
		"not a fighter": Handler(fixed{}, "dev", Unit{}, nil, WithFight(fightFixed{})),
	} {
		if body := get(t, h, "/v1/state").Body.String(); strings.Contains(body, `"fight"`) {
			t.Errorf("%s: body carries fight counts: %s", name, body)
		}
	}
}

func TestMetricsExposeTheFightCounters(t *testing.T) {
	body := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/metrics").Body.String()
	for _, name := range []string{"crew_swings_total", "crew_hits_landed_total", "crew_damage_taken_total"} {
		if !strings.Contains(body, name) {
			t.Errorf("metrics lack %s", name)
		}
	}
}

type tacticsFixed Tactics

func (f tacticsFixed) Tactics() Tactics { return Tactics(f) }

func TestStateCarriesTheTactics(t *testing.T) {
	at := time.Date(2026, 10, 30, 1, 2, 3, 0, time.UTC)
	on := true
	h := Handler(fixed{}, "dev", Unit{}, nil, WithTactics(tacticsFixed{Profile: "cand", Hash: "abc", AppliedAt: &at, TrainingEnabled: &on}))
	var body struct {
		Tactics *struct {
			Profile         string     `json:"profile"`
			Hash            string     `json:"hash"`
			AppliedAt       *time.Time `json:"applied_at"`
			TrainingEnabled *bool      `json:"training_enabled"`
		} `json:"tactics"`
	}
	if err := json.NewDecoder(get(t, h, "/v1/state").Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	got := body.Tactics
	if got == nil || got.Profile != "cand" || got.Hash != "abc" || got.AppliedAt == nil || !got.AppliedAt.Equal(at) || got.TrainingEnabled == nil || !*got.TrainingEnabled {
		t.Fatalf("tactics = %+v", got)
	}
}

func TestStateOmitsUnknownTacticsParts(t *testing.T) {
	h := Handler(fixed{}, "dev", Unit{}, nil, WithTactics(tacticsFixed{Profile: "default", Hash: "abc"}))
	raw := get(t, h, "/v1/state").Body.String()
	if !strings.Contains(raw, `"tactics":{"profile":"default","hash":"abc"}`) {
		t.Fatalf("body = %s", raw)
	}
}

func TestStateHasNoTacticsWithoutASource(t *testing.T) {
	if raw := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/v1/state").Body.String(); strings.Contains(raw, "tactics") {
		t.Fatalf("body = %s", raw)
	}
}

type sightingsFixed struct {
	s  life.Sightings
	ok bool
}

func (f sightingsFixed) Sightings() (life.Sightings, bool) { return f.s, f.ok }

func TestStateCarriesTheSessionsSightingsAndMovementCounts(t *testing.T) {
	seen := sightingsFixed{ok: true, s: life.Sightings{
		Health: []life.HealthSeen{{Seq: 1, Entity: "zombie", Health: 20}},
		Flags:  []life.FlagSeen{{Seq: 2, Type: "creeper", Charged: true}},
	}}
	fight := fightFixed{ok: true, s: life.FightSummary{Total: life.FightStats{SprintTicks: 40, MovementCorrections: 3}}}
	rec := get(t, Handler(fixed{}, "dev", Unit{}, nil, WithFight(fight), WithSightings(seen)), "/v1/state")
	var body struct {
		Seen  *life.Sightings `json:"seen"`
		Tasks struct {
			Fight struct {
				Total map[string]any `json:"total"`
			} `json:"fight"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("state is not JSON: %v", err)
	}
	if body.Seen == nil || body.Seen.Health[0].Entity != "zombie" || !body.Seen.Flags[0].Charged {
		t.Errorf("seen = %+v, want the sightings handed to the handler", body.Seen)
	}
	if body.Tasks.Fight.Total["sprint_ticks"] != 40.0 || body.Tasks.Fight.Total["movement_corrections"] != 3.0 {
		t.Errorf("fight total = %v, want sprint_ticks 40 and movement_corrections 3", body.Tasks.Fight.Total)
	}
}

func TestStateOmitsSeenForAUnitThatKeepsNone(t *testing.T) {
	for name, opts := range map[string][]Option{
		"no source":     nil,
		"not a warrior": {WithSightings(sightingsFixed{})},
	} {
		rec := get(t, Handler(fixed{}, "dev", Unit{}, nil, opts...), "/v1/state")
		if strings.Contains(rec.Body.String(), `"seen"`) {
			t.Errorf("%s: state carries seen: %s", name, rec.Body.String())
		}
	}
}

func TestStateListsEntitiesOnlyWhenAsked(t *testing.T) {
	each := func(f func(belief.Entity)) {
		f(belief.Entity{ID: 9, Type: "gameops:lion", Tamed: true, Sitting: true, Owner: 4})
		f(belief.Entity{ID: 3, Type: "minecraft:sheep"})
	}
	var plain, withList struct {
		Entities []EntityView `json:"entities"`
	}
	if err := json.Unmarshal(get(t, Handler(fixed{}, "dev", Unit{}, nil), "/v1/state").Body.Bytes(), &plain); err != nil || plain.Entities != nil {
		t.Fatalf("entities leaked without the option: %v %v", plain.Entities, err)
	}
	h := Handler(fixed{}, "dev", Unit{}, nil, WithEntities(each))
	if err := json.Unmarshal(get(t, h, "/v1/state").Body.Bytes(), &withList); err != nil {
		t.Fatal(err)
	}
	if len(withList.Entities) != 2 || withList.Entities[0].ID != 3 || !withList.Entities[1].Tamed || withList.Entities[1].Owner != 4 {
		t.Errorf("entities = %+v", withList.Entities)
	}
}

type nearbyFixed struct {
	n    life.Nearby
	seen *[3]float32
}

func (f nearbyFixed) Nearby(eye [3]float32) life.Nearby {
	if f.seen != nil {
		*f.seen = eye
	}
	return f.n
}

func TestStateCarriesTheNearbyCountsOnceTheUnitKnowsWhereItIs(t *testing.T) {
	var asked [3]float32
	src := nearbyFixed{n: life.Nearby{Hostiles: 4, Players: 1}, seen: &asked}
	known := fixed{Spawned: true, PositionKnown: true, Position: [3]float32{1, 65, 2}}

	rec := get(t, Handler(known, "dev", Unit{}, nil, WithNearby(src)), "/v1/state")
	var body struct {
		Threat *life.Nearby `json:"threat"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Threat == nil || *body.Threat != src.n {
		t.Fatalf("threat = %+v (%v) in %s", body.Threat, err, rec.Body)
	}
	if asked != known.Position {
		t.Errorf("counted around %v, want the unit's position %v", asked, known.Position)
	}
	for _, key := range []string{`"hostiles":4`, `"players":1`} {
		if !strings.Contains(rec.Body.String(), key) {
			t.Errorf("state lacks %s: %s", key, rec.Body)
		}
	}

	for name, h := range map[string]http.Handler{
		"no source":        Handler(known, "dev", Unit{}, nil),
		"position unknown": Handler(fixed{Spawned: true}, "dev", Unit{}, nil, WithNearby(src)),
		"not spawned":      Handler(fixed{PositionKnown: true}, "dev", Unit{}, nil, WithNearby(src)),
	} {
		if raw := get(t, h, "/v1/state").Body.String(); strings.Contains(raw, "threat") {
			t.Errorf("%s: threat reported: %s", name, raw)
		}
	}
}

type movementFixed struct{ n *uint64 }

func (m movementFixed) Corrections() uint64 { return *m.n }

func TestStateCarriesTheRunningCorrectionCount(t *testing.T) {
	var n uint64 = 7
	h := Handler(fixed{}, "dev", Unit{}, nil, WithMovement(movementFixed{&n}))
	read := func() map[string]any {
		var body struct {
			Movement map[string]any `json:"movement"`
		}
		if err := json.Unmarshal(get(t, h, "/v1/state").Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Movement
	}
	if got := read(); got["corrections"] != 7.0 {
		t.Errorf("movement = %v, want corrections 7", got)
	}
	n = 19
	if got := read(); got["corrections"] != 19.0 {
		t.Errorf("movement = %v, want the count to follow the source", got)
	}
}

func TestStateReportsAZeroCountAndOmitsMovementForAUnitWithNoSource(t *testing.T) {
	var zero uint64
	if body := get(t, Handler(fixed{}, "dev", Unit{}, nil, WithMovement(movementFixed{&zero})), "/v1/state").Body.String(); !strings.Contains(body, `"movement":{"corrections":0}`) {
		t.Errorf("a quiet unit must report 0, not nothing: %s", body)
	}
	if body := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/v1/state").Body.String(); strings.Contains(body, `"movement"`) {
		t.Errorf("state carries movement without a source: %s", body)
	}
}

func TestStateReportsThePlanOnlyOfAUnitThatHasOne(t *testing.T) {
	without := get(t, Handler(fixed{}, "dev", Unit{}, nil), "/v1/state").Body.String()
	if strings.Contains(without, `"plan"`) {
		t.Errorf("a unit with no plan reports one: %s", without)
	}
	with := get(t, Handler(fixed{}, "dev", Unit{}, nil, WithPlan(func() bool { return false })), "/v1/state").Body.String()
	if !strings.Contains(with, `"plan":{"due":false}`) {
		t.Errorf("body = %s", with)
	}
}

// Whoever decides a unit is empty has to tell a unit with a clear grid from one
// that cannot say, so false is sent and unknown is left out.
func TestStateSaysWhetherACraftingGridHoldsSomething(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		opts []Option
		want string
	}{
		"held":       {[]Option{WithGrid(func() *bool { return &yes })}, `"grid_held":true`},
		"clear":      {[]Option{WithGrid(func() *bool { return &no })}, `"grid_held":false`},
		"cannot say": {[]Option{WithGrid(func() *bool { return nil })}, ""},
		"not wired":  {nil, ""},
	} {
		body := get(t, Handler(fixed{Spawned: true}, "dev", Unit{}, nil, c.opts...), "/v1/state").Body.String()
		if c.want == "" && strings.Contains(body, "grid_held") || !strings.Contains(body, c.want) {
			t.Errorf("%s: %s", name, body)
		}
	}
}

// sourceAfter is a snapshot that counts when it was taken.
type sourceAfter struct{ asked *[]string }

func (s sourceAfter) Snapshot() belief.Snapshot {
	*s.asked = append(*s.asked, "snapshot")
	return belief.Snapshot{Spawned: true}
}

// An item moving from a grid to the inventory between the two reads must show
// in one of them, so the grid is read first.
func TestStateAsksTheGridBeforeTheInventory(t *testing.T) {
	var asked []string
	no := false
	h := Handler(sourceAfter{&asked}, "dev", Unit{}, nil, WithGrid(func() *bool {
		asked = append(asked, "grid")
		return &no
	}))
	get(t, h, "/v1/state")
	if len(asked) < 2 || asked[0] != "grid" || asked[len(asked)-1] != "snapshot" {
		t.Errorf("read in the order %v", asked)
	}
}
