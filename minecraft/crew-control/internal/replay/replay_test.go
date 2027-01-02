package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/worldcol"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
)

func track(unit string, n int, step time.Duration) []Sample {
	out := make([]Sample, n)
	for i := range out {
		out[i] = Sample{Unit: unit, At: t0.Add(time.Duration(i) * step), X: float64(i), Y: 64, Z: -float64(i) / 2}
	}
	return out
}

func storeCases(t *testing.T, s Store) {
	if err := s.Append(ctx, append(track("crew-01", 10, 2*time.Second), track("crew-02", 10, 2*time.Second)...)); err != nil {
		t.Fatal(err)
	}
	all, err := s.Query(ctx, Query{Since: t0, Until: t0.Add(time.Hour)})
	if err != nil || len(all.Samples) != 20 || all.Next != nil {
		t.Fatalf("all: %d samples, next %v, %v", len(all.Samples), all.Next, err)
	}
	for i := 1; i < len(all.Samples); i++ {
		if all.Samples[i].At.Before(all.Samples[i-1].At) {
			t.Fatal("not oldest first")
		}
	}

	// Paging with a page size that splits equal timestamps must neither skip
	// nor repeat a sample.
	var got []Sample
	q := Query{Since: t0, Until: t0.Add(time.Hour), Limit: 3}
	for pages := 0; ; pages++ {
		if pages > 20 {
			t.Fatal("paging did not end")
		}
		p, err := s.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, p.Samples...)
		if p.Next == nil {
			break
		}
		q.Cursor = *p.Next
	}
	if len(got) != 20 {
		t.Fatalf("paged %d samples, want 20", len(got))
	}
	seen := map[int64]bool{}
	for _, g := range got {
		if seen[g.ID] {
			t.Fatalf("sample %d repeated", g.ID)
		}
		seen[g.ID] = true
	}

	one, _ := s.Query(ctx, Query{Unit: "crew-02", Since: t0.Add(4 * time.Second), Until: t0.Add(8 * time.Second)})
	if len(one.Samples) != 3 || one.Samples[0].X != 2 || one.Samples[2].X != 4 {
		t.Errorf("unit and range filter: %+v", one.Samples)
	}

	n, err := s.Prune(ctx, t0.Add(10*time.Second))
	if err != nil || n != 10 {
		t.Fatalf("prune: %d, %v", n, err)
	}
	left, _ := s.Query(ctx, Query{})
	if len(left.Samples) != 10 {
		t.Errorf("after prune: %d", len(left.Samples))
	}
}

func TestMemoryStore(t *testing.T) { storeCases(t, NewMemory()) }

func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	sql, err := os.ReadFile("../../migrations/V14__minecraft_crew_position.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`CREATE SCHEMA IF NOT EXISTS minecraft`, string(sql), `TRUNCATE ` + table} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	storeCases(t, NewPostgres(pool))
}

func TestPostgresWorldColumnsAcrossMigration(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, table := range []string{"crew_work", "crew_event", "crew_position", "crew_alert", "crew_job", "crew_place", "crew_stock"} {
		if _, err := p.Exec(ctx, `ALTER TABLE minecraft.`+table+` DROP COLUMN IF EXISTS world`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Exec(ctx, `TRUNCATE minecraft.crew_position`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `DROP TABLE IF EXISTS minecraft.crew_unit, minecraft.crew_world`); err != nil {
		t.Fatal(err)
	}
	worldcol.For(p).Configure(func(unit string) string {
		if unit == "crew-fwb" {
			return "fwb"
		}
		return "crew-lab"
	}, nil)
	store := NewPostgres(p)
	if code, _ := serve(t, store, true, rng(url.Values{"world": {"crew-lab"}})); code != http.StatusBadRequest {
		t.Fatalf("world filter before V17: status %d, want 400", code)
	}
	if err := store.Append(ctx, []Sample{{Unit: "crew-lab", At: t0, X: 1, Y: 64, Z: 1}}); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/V17__minecraft_crew_worlds.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, string(migration)); err != nil {
		t.Fatalf("V17: %v", err)
	}
	worldcol.For(p).Invalidate()
	if err := store.Append(ctx, []Sample{
		{Unit: "crew-lab", At: t0.Add(time.Second), X: 2, Y: 64, Z: 2},
		{Unit: "crew-fwb", At: t0.Add(2 * time.Second), X: 3, Y: 64, Z: 3},
	}); err != nil {
		t.Fatal(err)
	}
	for world, want := range map[string]struct {
		unit  string
		count int
	}{
		"crew-lab": {unit: "crew-lab", count: 2}, "fwb": {unit: "crew-fwb", count: 1},
	} {
		page, err := store.Query(ctx, Query{World: world})
		if err != nil || len(page.Samples) != want.count {
			t.Fatalf("world %s: samples=%+v err=%v", world, page.Samples, err)
		}
		for _, sample := range page.Samples {
			if sample.Unit != want.unit {
				t.Fatalf("world %s returned unit %s", world, sample.Unit)
			}
		}
	}
}

func TestPostgresFailedWorldProbeIsNotAMissingSchema(t *testing.T) {
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("CREW_PG_TEST_DSN not set")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Exec(ctx, `TRUNCATE minecraft.crew_position`); err != nil {
		t.Fatal(err)
	}
	probe := worldcol.For(p)
	probe.Configure(func(unit string) string {
		if unit == "crew-fwb" {
			return "fwb"
		}
		return "crew-lab"
	}, nil)
	probe.TestingTimeouts(200*time.Millisecond, time.Hour)
	probe.Invalidate()

	held, err := p.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			held.Release()
			released = true
		}
	}
	t.Cleanup(release)
	present, err := probe.Present(ctx)
	if err == nil || present {
		t.Fatalf("blocked probe: present=%v err=%v, want an error", present, err)
	}
	release()

	store := NewPostgres(p)
	if code, _ := serve(t, store, true, rng(url.Values{"world": {"fwb"}})); code != http.StatusServiceUnavailable {
		t.Fatalf("world filter after a failed probe: status %d, want 503", code)
	}
	if err := store.Append(ctx, []Sample{{Unit: "crew-fwb", At: t0, X: 1, Y: 64, Z: 1}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("append after a failed probe: %v, want ErrUnavailable", err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM minecraft.crew_position WHERE unit = 'crew-fwb'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("failed probe inserted %d crew-fwb rows", n)
	}

	probe.Invalidate()
	if err := store.Append(ctx, []Sample{{Unit: "crew-fwb", At: t0, X: 1, Y: 64, Z: 1}}); err != nil {
		t.Fatal(err)
	}
	if code, body := serve(t, store, true, rng(url.Values{"world": {"fwb"}})); code != http.StatusOK {
		t.Fatalf("world filter after recovery: status %d %v, want 200", code, body)
	}
	var world string
	if err := p.QueryRow(ctx, `SELECT world FROM minecraft.crew_position WHERE unit = 'crew-fwb'`).Scan(&world); err != nil || world != "fwb" {
		t.Fatalf("crew-fwb world=%q err=%v, want fwb", world, err)
	}
}

type brokenStore struct{}

func (brokenStore) Append(context.Context, []Sample) error { return ErrUnavailable }
func (brokenStore) Query(context.Context, Query) (Page, error) {
	return Page{}, ErrUnavailable
}
func (brokenStore) Prune(context.Context, time.Time) (int, error) { return 0, ErrUnavailable }

func TestFallbackServesFromMemoryWhileTheDatabaseIsAway(t *testing.T) {
	f := NewFallback(logging.New("error"))
	if !f.Degraded() {
		t.Error("a store with no database must report itself degraded")
	}
	if err := f.Append(ctx, track("crew-01", 3, time.Second)); err != nil {
		t.Fatal(err)
	}
	f.SetPrimary(brokenStore{})
	if err := f.Append(ctx, track("crew-01", 3, time.Second)); err != nil {
		t.Fatal(err)
	}
	p, err := f.Query(ctx, Query{})
	if err != nil || len(p.Samples) != 6 {
		t.Fatalf("memory read: %d, %v", len(p.Samples), err)
	}
	f.SetPrimary(NewMemory())
	if err := f.Append(ctx, track("crew-01", 2, time.Second)); err != nil || f.Degraded() {
		t.Errorf("a recovered primary must clear the degraded flag: %v", err)
	}
	p, _ = f.Query(ctx, Query{})
	if len(p.Samples) != 2 {
		t.Errorf("reads must follow the primary once it answers, got %d", len(p.Samples))
	}
}

type fakeSource struct {
	pos    []telemetry.Position
	status []telemetry.Status
}

func (f *fakeSource) Positions() []telemetry.Position { return f.pos }
func (f *fakeSource) Snapshot() []telemetry.Status    { return f.status }

func online(id string) telemetry.Status { return telemetry.Status{ID: id, Online: true} }

func TestRecorderStoresMovementAndKeepaliveOnly(t *testing.T) {
	src := &fakeSource{
		pos:    []telemetry.Position{{ID: "a", X: 10, Y: 64, Z: 5, Known: true}, {ID: "b", X: 1, Y: 64, Z: 1, Known: true}},
		status: []telemetry.Status{online("a"), online("b")},
	}
	r := NewRecorder(NewMemory())
	if got := r.Sample(src, t0); len(got) != 2 {
		t.Fatalf("first reading stores every unit, got %d", len(got))
	}
	src.pos[0].X = 11
	got := r.Sample(src, t0.Add(2*time.Second))
	if len(got) != 1 || got[0].Unit != "a" || got[0].X != 11 {
		t.Fatalf("only the unit that moved: %+v", got)
	}
	if got := r.Sample(src, t0.Add(4*time.Second)); len(got) != 0 {
		t.Fatalf("a standing fleet stores nothing: %+v", got)
	}
	if got := r.Sample(src, t0.Add(Keepalive+3*time.Second)); len(got) != 2 {
		t.Fatalf("a keepalive row per standing unit after %s, got %d", Keepalive, len(got))
	}
}

func TestRecorderForgetsUnitsThatLeave(t *testing.T) {
	src := &fakeSource{
		pos:    []telemetry.Position{{ID: "a", X: 10, Known: true}, {ID: "n", X: 3, Dim: -1, Known: true}, {ID: "u", Known: false}},
		status: []telemetry.Status{online("a"), online("n"), online("u")},
	}
	r := NewRecorder(NewMemory())
	if got := r.Sample(src, t0); len(got) != 1 || got[0].Unit != "a" {
		t.Fatalf("only a known overworld position is stored: %+v", got)
	}
	src.status[0].Dead = true
	r.Sample(src, t0.Add(2*time.Second))
	src.status[0].Dead = false
	if got := r.Sample(src, t0.Add(4*time.Second)); len(got) != 1 {
		t.Errorf("the first reading after a death must be stored even without movement: %+v", got)
	}
}

func TestRecorderReportsTheSamplesItLeavesOutOfTheOverworld(t *testing.T) {
	src := &fakeSource{
		pos: []telemetry.Position{
			{ID: "a", X: 10, Known: true},
			{ID: "n", X: 3, Dim: 1, Known: true},
			{ID: "e", X: 3, Dim: 2, Known: true},
			{ID: "x", X: 3, Dim: 9, Known: true},
			{ID: "off", X: 3, Dim: 1, Known: true},
			{ID: "u", Dim: 1, Known: false},
		},
		status: []telemetry.Status{online("a"), online("n"), online("e"), online("x"), {ID: "off"}, online("u")},
	}
	r := NewRecorder(NewMemory())
	var dropped []int32
	r.OnDrop = func(p telemetry.Position) { dropped = append(dropped, p.Dim) }
	if got := r.Sample(src, t0); len(got) != 1 || got[0].Unit != "a" {
		t.Fatalf("only the overworld unit is stored: %+v", got)
	}
	if len(dropped) != 3 || dropped[0] != 1 || dropped[1] != 2 || dropped[2] != 9 {
		t.Errorf("dropped dims = %v, want [1 2 9] and nothing for the offline or unlocated unit", dropped)
	}
}

type gate bool

func (g gate) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{ID: "o"}, bool(g) }

func serve(t *testing.T, s Store, signedIn bool, query string) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	NewAPI(s).MountOperator(mux, gate(signedIn), func(id string) bool { return id == "crew-01" || id == "crew-02" })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/replay/positions?"+query, nil))
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func rng(extra url.Values) string {
	v := url.Values{"since": {t0.Format(time.RFC3339)}, "until": {t0.Add(time.Hour).Format(time.RFC3339)}}
	for k, x := range extra {
		v[k] = x
	}
	return v.Encode()
}

func TestAPIIsOperatorOnly(t *testing.T) {
	s := NewMemory()
	_ = s.Append(ctx, track("crew-01", 3, time.Second))
	code, body := serve(t, s, false, rng(nil))
	if code != 401 || body["samples"] != nil {
		t.Errorf("signed out: %d %v", code, body)
	}
}

func TestAPIWorldFilterDoesNotUseMemory(t *testing.T) {
	rows := track("crew-01", 1, time.Second)
	s := NewMemory()
	if err := s.Append(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if code, body := serve(t, s, true, rng(url.Values{"world": {"not a world"}})); code != http.StatusBadRequest || body["samples"] != nil {
		t.Errorf("memory invalid world: %d %v", code, body)
	}
	if code, body := serve(t, s, true, rng(url.Values{"world": {"crew-lab"}})); code != http.StatusBadRequest || body["samples"] != nil {
		t.Errorf("memory world filter: %d %v", code, body)
	}
}

func TestFallbackWorldFilterWaitsForTheDatabase(t *testing.T) {
	f := NewFallback(logging.New("error"))
	if err := f.Append(ctx, track("crew-01", 1, time.Second)); err != nil {
		t.Fatal(err)
	}
	if code, body := serve(t, f, true, rng(url.Values{"world": {"not a world"}})); code != http.StatusBadRequest || body["samples"] != nil {
		t.Errorf("invalid world: %d %v", code, body)
	}
	if code, body := serve(t, f, true, rng(url.Values{"world": {"crew-lab"}})); code != http.StatusServiceUnavailable || body["samples"] != nil {
		t.Errorf("world filter without database: %d %v, want 503", code, body)
	}
}

func TestFallbackWorldFilterUsesMemoryWorldsWhenNoDatabaseIsConfigured(t *testing.T) {
	f := NewFallback(logging.New("error"))
	f.SetMemoryWorlds(func(unit string) string {
		if unit == "crew-02" {
			return "fwb"
		}
		return "crew-lab"
	})
	if err := f.Append(ctx, append(track("crew-01", 1, time.Second), track("crew-02", 1, time.Second)...)); err != nil {
		t.Fatal(err)
	}
	code, body := serve(t, f, true, rng(url.Values{"world": {"fwb"}}))
	if code != http.StatusOK {
		t.Fatalf("memory worlds: %d %v, want 200", code, body)
	}
	samples, _ := body["samples"].([]any)
	if len(samples) != 1 {
		t.Fatalf("fwb samples: %v", body)
	}
}

func TestAPIRejectsBadRanges(t *testing.T) {
	s := NewMemory()
	for name, q := range map[string]string{
		"no range":      "",
		"inverted":      url.Values{"since": {t0.Add(time.Hour).Format(time.RFC3339)}, "until": {t0.Format(time.RFC3339)}}.Encode(),
		"too long":      url.Values{"since": {t0.Format(time.RFC3339)}, "until": {t0.Add(25 * time.Hour).Format(time.RFC3339)}}.Encode(),
		"bad limit":     rng(url.Values{"limit": {"0"}}),
		"huge limit":    rng(url.Values{"limit": {fmt.Sprint(MaxLimit + 1)}}),
		"bad cursor":    rng(url.Values{"cursor": {"nope"}}),
		"bad timestamp": rng(url.Values{"since": {"yesterday"}}),
	} {
		if code, _ := serve(t, s, true, q); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if code, _ := serve(t, s, true, rng(url.Values{"unit": {"crew-99"}})); code != 404 {
		t.Errorf("unknown unit: %d, want 404", code)
	}
}

// What an operator replays is what the unit reported: the recorded rows, read
// back through the route, match field for field and in order.
func TestAPIReturnsTheRecordedRowsInOrderAndPages(t *testing.T) {
	s := NewMemory()
	rows := append(track("crew-01", 300, 2*time.Second), track("crew-02", 300, 2*time.Second)...)
	rows[7].X, rows[7].Z = 12.3456, -9.8765
	_ = s.Append(ctx, rows)

	var got []map[string]any
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		extra := url.Values{"limit": {"250"}}
		if cursor != "" {
			extra.Set("cursor", cursor)
		}
		code, body := serve(t, s, true, rng(extra))
		if code != 200 {
			t.Fatalf("status %d", code)
		}
		for _, x := range body["samples"].([]any) {
			got = append(got, x.(map[string]any))
		}
		next, _ := body["next"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(got) != 600 {
		t.Fatalf("%d samples across pages, want 600", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i]["t"].(float64) < got[i-1]["t"].(float64) {
			t.Fatal("samples out of order")
		}
	}
	for _, g := range got {
		if g["u"] == "crew-01" && g["t"].(float64) == float64(t0.Add(14*time.Second).UnixMilli()) {
			if g["x"] != 12.35 || g["z"] != -9.88 || g["y"] != 64.0 {
				t.Errorf("sample did not match the stored row: %v", g)
			}
			return
		}
	}
	t.Error("the edited sample was not returned")
}

func TestAPIStoreErrors(t *testing.T) {
	if code, _ := serve(t, brokenStore{}, true, rng(nil)); code != 503 {
		t.Errorf("unavailable store: %d, want 503", code)
	}
}

func TestFallbackFailureDuringPagingIsAnError(t *testing.T) {
	f := NewFallback(logging.New("error"))
	db := NewMemory()
	_ = db.Append(ctx, track("crew-01", 4, time.Second))
	f.SetPrimary(db)
	first, err := f.Query(ctx, Query{Limit: 2})
	if err != nil || first.Next == nil {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	// Memory holds samples too, so only the cursor says where paging belongs.
	_ = f.mem.Append(ctx, track("crew-01", 9, time.Second))
	f.SetPrimary(brokenStore{})
	if _, err := f.Query(ctx, Query{Limit: 2, Cursor: *first.Next}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("second page = %v, want ErrUnavailable", err)
	}
}

func TestFallbackKeepsAMemoryReadOnMemory(t *testing.T) {
	f := NewFallback(logging.New("error"))
	_ = f.Append(ctx, track("crew-01", 4, time.Second))
	first, err := f.Query(ctx, Query{Limit: 2})
	if err != nil || first.Next == nil {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	cur, err := decodeCursor(encodeCursor(*first.Next))
	if err != nil {
		t.Fatal(err)
	}
	f.SetPrimary(NewMemory())
	rest, err := f.Query(ctx, Query{Limit: 2, Cursor: cur})
	if err != nil || len(rest.Samples) != 2 {
		t.Fatalf("rest of a memory read: %d, %v", len(rest.Samples), err)
	}
}

func TestFallbackWithNothingHeldReportsTheOutage(t *testing.T) {
	f := NewFallback(logging.New("error"))
	f.SetPrimary(brokenStore{})
	if code, _ := serve(t, f, true, rng(nil)); code != 503 {
		t.Errorf("status = %d, want 503", code)
	}
}

// The recorder reports nothing itself, so this log is the only sign of a
// failed write.
func TestFallbackLogsEachWriteOutageOnce(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = out
	f := NewFallback(logging.New("error"))
	os.Stderr = stderr

	write := func() { _ = f.Append(ctx, track("crew-01", 1, time.Second)) }
	f.SetPrimary(brokenStore{})
	write()
	write()
	f.SetPrimary(NewMemory())
	write()
	f.SetPrimary(brokenStore{})
	write()

	raw, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "replay_store_degraded"); n != 2 {
		t.Errorf("logged %d outages, want 2:\n%s", n, raw)
	}
}
