package work

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

const token = "s3cret"

type rig struct {
	api      *API
	store    *Memory
	srv      *httptest.Server
	notified atomic.Value
}

func newRig(t *testing.T, s Store) *rig {
	t.Helper()
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"},{"id":"crew-02","name":"Basalt","url":"http://crew-02:8080"}]`)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{}
	if m, ok := s.(*Memory); ok {
		r.store = m
	}
	mux := http.NewServeMux()
	r.api = Routes(mux, s, units, token, func(u string) { r.notified.Store(u) })
	r.srv = httptest.NewServer(mux)
	t.Cleanup(r.srv.Close)
	return r
}

func (r *rig) do(t *testing.T, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestPollReturnsQueuedTaskAndCommandInWireFormat(t *testing.T) {
	r := newRig(t, NewMemory())
	task := must(t, r.store, "crew-01", KindTask, tpl)
	cmd := must(t, r.store, "crew-01", KindCommand, stop)

	got := readBody(t, r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil))
	if want := fmt.Sprintf(`{"id":%q,"kind":"command","command":{"name":"stop"}}`, cmd.ID); got != want {
		t.Fatalf("command: %s\nwant %s", got, want)
	}
	got = readBody(t, r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil))
	if want := fmt.Sprintf(`{"id":%q,"kind":"task","template":{"kind":"goto","x":1}}`, task.ID); got != want {
		t.Fatalf("task: %s\nwant %s", got, want)
	}
}

func TestCommandOnlyPollNeverReturnsTasks(t *testing.T) {
	r := newRig(t, NewMemory())
	task := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s&kinds=command", "", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("command-only poll returned task %s with status %d", task.ID, resp.StatusCode)
	}
	command := must(t, r.store, "crew-01", KindCommand, stop)
	r.api.Wake("crew-01")
	got := readBody(t, r.do(t, "GET", "/v1/units/crew-01/work?wait=1s&kinds=command", "", nil))
	if want := fmt.Sprintf(`{"id":%q,"kind":"command","command":{"name":"stop"}}`, command.ID); got != want {
		t.Fatalf("command-only response %s, want %s", got, want)
	}
}

func TestPollRejectsUnknownOrRepeatedKinds(t *testing.T) {
	r := newRig(t, NewMemory())
	for _, query := range []string{"kinds=task", "kinds=", "kinds=command&kinds=command"} {
		resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s&"+query, "", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("query %q: status %d, want 400", query, resp.StatusCode)
		}
	}
}

func TestPollTimesOutWith204(t *testing.T) {
	r := newRig(t, NewMemory())
	start := time.Now()
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil)
	if resp.StatusCode != 204 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %v", d)
	}
}

func TestPollReturnsAtOnceWhenWoken(t *testing.T) {
	r := newRig(t, NewMemory())
	done := make(chan string, 1)
	go func() {
		done <- readBody(t, r.do(t, "GET", "/v1/units/crew-01/work?wait=20s", "", nil))
	}()
	time.Sleep(200 * time.Millisecond)
	it := must(t, r.store, "crew-01", KindTask, tpl)
	r.api.Wake("crew-01")
	select {
	case body := <-done:
		if !strings.Contains(body, it.ID.String()) {
			t.Fatalf("body %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("poll did not return after wake")
	}
}

func TestWakeForAnotherUnitDoesNotEndThePoll(t *testing.T) {
	r := newRig(t, NewMemory())
	start := time.Now()
	go func() { time.Sleep(100 * time.Millisecond); r.api.Wake("crew-02") }()
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil)
	if resp.StatusCode != 204 || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("status %d after %v", resp.StatusCode, time.Since(start))
	}
}

func TestWaitIsClampedAndDefaulted(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"": maxWait, "nonsense": maxWait, "0s": time.Second, "-5s": time.Second,
		"1h": maxWait, "3s": 3 * time.Second,
	} {
		if got := parseWait(in); got != want {
			t.Errorf("parseWait(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestEventUpdatesItem(t *testing.T) {
	r := newRig(t, NewMemory())
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events",
		fmt.Sprintf(`{"id":%q,"state":"running","progress":40}`, it.ID), nil)
	if resp.StatusCode != 204 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	got, _ := r.store.Recent(ctx, "crew-01", 1)
	if got[0].State != Running || got[0].Progress != 40 {
		t.Fatalf("%+v", got[0])
	}
	if r.notified.Load() != "crew-01" {
		t.Fatal("notify not called")
	}

	r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"done","progress":100}`, it.ID), nil)
	resp = r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"running","progress":1}`, it.ID), nil)
	got, _ = r.store.Recent(ctx, "crew-01", 1)
	if resp.StatusCode != 204 || got[0].State != Done {
		t.Fatalf("terminal event: status %d state %s", resp.StatusCode, got[0].State)
	}
}

// A unit that reports the reason code and session beside the state must not
// be refused for them, or it would have to send every failure twice.
func TestEventAcceptsReasonCodeAndSession(t *testing.T) {
	r := newRig(t, NewMemory())
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events",
		fmt.Sprintf(`{"id":%q,"state":"failed","progress":3,"reason":"no axe in inventory","reason_code":"missing_tool","session_id":"6a36f7ecb575"}`, it.ID), nil)
	if resp.StatusCode != 204 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got, _ := r.store.Recent(ctx, "crew-01", 1); got[0].State != Failed || got[0].Reason != "no axe in inventory" {
		t.Fatalf("%+v", got[0])
	}
}

func TestUnitEventReachesTheHook(t *testing.T) {
	r := newRig(t, NewMemory())
	var gotUnit, gotBody string
	r.api.OnUnitEvent = func(unit string, body []byte) error {
		gotUnit, gotBody = unit, string(body)
		if strings.Contains(gotBody, "bad") {
			return errors.New("refused")
		}
		return nil
	}
	if resp := r.do(t, "POST", "/v1/units/crew-01/unit-events", `{"kind":"kit_failed"}`, nil); resp.StatusCode != 204 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if gotUnit != "crew-01" || gotBody != `{"kind":"kit_failed"}` {
		t.Fatalf("hook got %q %q", gotUnit, gotBody)
	}
	for name, c := range map[string]struct {
		path, body string
		hdr        map[string]string
		want       int
	}{
		"refused by the hook": {"/v1/units/crew-01/unit-events", `bad`, nil, 400},
		"too large":           {"/v1/units/crew-01/unit-events", strings.Repeat("a", 5000), nil, 413},
		"no token":            {"/v1/units/crew-01/unit-events", `{}`, map[string]string{"Authorization": "Bearer nope"}, 401},
		"unknown unit":        {"/v1/units/crew-99/unit-events", `{}`, nil, 404},
	} {
		if resp := r.do(t, "POST", c.path, c.body, c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, c.want)
		}
	}
}

func TestUnitEventWithNoHookIsDropped(t *testing.T) {
	r := newRig(t, NewMemory())
	if resp := r.do(t, "POST", "/v1/units/crew-01/unit-events", `{"kind":"kit_failed"}`, nil); resp.StatusCode != 204 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestEventRefusals(t *testing.T) {
	r := newRig(t, NewMemory())
	it := must(t, r.store, "crew-01", KindTask, tpl)
	for name, c := range map[string]struct {
		path, body string
		want       int
	}{
		"unknown id":    {"/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"running"}`, uuid.New()), 404},
		"other unit":    {"/v1/units/crew-02/events", fmt.Sprintf(`{"id":%q,"state":"running"}`, it.ID), 404},
		"bad state":     {"/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"queued"}`, it.ID), 400},
		"bad id":        {"/v1/units/crew-01/events", `{"id":"x","state":"running"}`, 400},
		"unknown field": {"/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"running","x":1}`, it.ID), 400},
		"trailing data": {"/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"running"} {}`, it.ID), 400},
		"too large":     {"/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"failed","reason":%q}`, it.ID, strings.Repeat("a", 5000)), 413},
	} {
		if resp := r.do(t, "POST", c.path, c.body, nil); resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, c.want)
		}
	}
	if got, _ := r.store.Recent(ctx, "crew-01", 1); got[0].State != Queued {
		t.Fatalf("a refused event changed the item: %+v", got[0])
	}
}

func TestRefusals(t *testing.T) {
	r := newRig(t, NewMemory())
	for name, c := range map[string]struct {
		method, path string
		hdr          map[string]string
		want         int
	}{
		"no token":     {"GET", "/v1/units/crew-01/work?wait=1s", map[string]string{"Authorization": ""}, 401},
		"wrong token":  {"GET", "/v1/units/crew-01/work?wait=1s", map[string]string{"Authorization": "Bearer nope"}, 401},
		"wrong scheme": {"GET", "/v1/units/crew-01/work?wait=1s", map[string]string{"Authorization": "Basic " + token}, 401},
		"xff":          {"GET", "/v1/units/crew-01/work?wait=1s", map[string]string{"X-Forwarded-For": "1.2.3.4"}, 404},
		"unknown unit": {"GET", "/v1/units/crew-99/work?wait=1s", nil, 404},
		"events token": {"POST", "/v1/units/crew-01/events", map[string]string{"Authorization": "Bearer nope"}, 401},
		"events xff":   {"POST", "/v1/units/crew-01/events", map[string]string{"X-Forwarded-For": "1.2.3.4"}, 404},
		"events unit":  {"POST", "/v1/units/crew-99/events", nil, 404},
	} {
		if resp := r.do(t, c.method, c.path, "{}", c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, c.want)
		}
	}
}

func TestStoreNotConnectedAnswers503(t *testing.T) {
	r := newRig(t, &Lazy{})
	if resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil); resp.StatusCode != 503 {
		t.Fatalf("work: %d", resp.StatusCode)
	}
	body := fmt.Sprintf(`{"id":%q,"state":"running"}`, uuid.New())
	if resp := r.do(t, "POST", "/v1/units/crew-01/events", body, nil); resp.StatusCode != 503 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
}

func TestEmptyTokenRegistersNoRoutes(t *testing.T) {
	units, _ := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`)
	mux := http.NewServeMux()
	Routes(mux, NewMemory(), units, "", nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, c := range []struct{ method, path, auth string }{
		{"GET", "/v1/units/crew-01/work?wait=1s", "Bearer "},
		{"GET", "/v1/units/crew-01/work?wait=1s", ""},
		{"POST", "/v1/units/crew-01/events", "Bearer "},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader("{}"))
		req.Header.Set("Authorization", c.auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s %s: status %d, want 404", c.method, c.path, resp.StatusCode)
		}
	}
}

func TestPollWakesForRedeliveryDueMidWait(t *testing.T) {
	r := newRig(t, NewMemory())
	var skew atomic.Int64
	r.api.now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	it := must(t, r.store, "crew-01", KindTask, tpl)
	if resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil); resp.StatusCode != 200 {
		t.Fatalf("first delivery: %d", resp.StatusCode)
	}
	// Half a second of real time from the 30 s mark; the poll's own wait is
	// far longer than that.
	skew.Store(int64(29*time.Second + 500*time.Millisecond))
	start := time.Now()
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=20s", "", nil)
	body := readBody(t, resp)
	if !strings.Contains(body, it.ID.String()) {
		t.Fatalf("body %s", body)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("redelivery took %v, should follow the due time", d)
	}
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return strings.TrimSpace(sb.String())
}

func TestDeliveryNotifiesOperators(t *testing.T) {
	r := newRig(t, NewMemory())
	must(t, r.store, "crew-01", KindTask, tpl)
	readBody(t, r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil))
	if r.notified.Load() != "crew-01" {
		t.Fatal("a delivery did not notify, so live consoles keep showing the item as queued")
	}
	if got, _ := r.store.Recent(ctx, "crew-01", 1); got[0].State != Delivered {
		t.Fatalf("state %s, want delivered", got[0].State)
	}
}

func TestEventSeenReachesTheHook(t *testing.T) {
	r := newRig(t, NewMemory())
	var got []Seen
	var unit string
	r.api.OnSeen = func(u string, s Seen) { unit = u; got = append(got, s) }
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"running","progress":10,"seen":{"chest":{"x":3,"y":64,"z":-7},"items":{"oak_log":12,"cobblestone":0},"at":"2026-10-20T10:00:00Z"}}`, it.ID), nil)
	if resp.StatusCode != 204 || len(got) != 1 || unit != "crew-01" {
		t.Fatalf("status %d, seen %+v", resp.StatusCode, got)
	}
	s := got[0]
	if s.Chest.X != 3 || s.Chest.Y != 64 || s.Chest.Z != -7 || s.Items["oak_log"] != 12 || s.Partial || !s.At.Equal(time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", s)
	}
}

func TestSeenItemNamesMayCarryDigits(t *testing.T) {
	r := newRig(t, NewMemory())
	var got []Seen
	r.api.OnSeen = func(_ string, s Seen) { got = append(got, s) }
	it := must(t, r.store, "crew-01", KindTask, tpl)
	for _, name := range []string{"music_disc_13", "item#5"} {
		r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
			`{"id":%q,"state":"running","progress":10,"seen":{"chest":{"x":3,"y":64,"z":-7},"items":{%q:1},"at":"2026-10-20T10:00:00Z"}}`, it.ID, name), nil)
	}
	if len(got) != 1 || got[0].Items["music_disc_13"] != 1 {
		t.Fatalf("seen %+v, want only the digit-bearing name accepted", got)
	}
}

func TestPartialSeenReachesTheHook(t *testing.T) {
	r := newRig(t, NewMemory())
	var got []Seen
	r.api.OnSeen = func(_ string, s Seen) { got = append(got, s) }
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","progress":100,"seen":{"chest":{"x":3,"y":64,"z":-7},"items":{"oak_log":12},"at":"2026-10-20T10:00:00Z","partial":true}}`, it.ID), nil)
	if resp.StatusCode != 204 || len(got) != 1 || !got[0].Partial || got[0].Items["oak_log"] != 12 {
		t.Fatalf("status %d, seen %+v", resp.StatusCode, got)
	}
}

func TestSeenIsRecordedBeforeTheStateIsApplied(t *testing.T) {
	r := newRig(t, NewMemory())
	it := must(t, r.store, "crew-01", KindTask, tpl)
	var stateWhenSeen string
	r.api.OnSeen = func(string, Seen) {
		got, _ := r.store.Get(ctx, it.ID)
		stateWhenSeen = got.State
	}
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","progress":100,"seen":{"chest":{"x":1,"y":2,"z":3},"items":{},"at":"2026-10-20T10:00:00Z"}}`, it.ID), nil)
	if resp.StatusCode != 204 || stateWhenSeen == "" || stateWhenSeen == Done {
		t.Fatalf("status %d; the task was already %q when its stock was recorded", resp.StatusCode, stateWhenSeen)
	}
}

func TestMalformedSeenIsIgnoredButStateApplies(t *testing.T) {
	for name, seen := range map[string]string{
		"wrong type":     `"chest"`,
		"bad item name":  `{"chest":{"x":1,"y":2,"z":3},"items":{"Oak Log":1},"at":"2026-10-20T10:00:00Z"}`,
		"negative count": `{"chest":{"x":1,"y":2,"z":3},"items":{"oak_log":-1},"at":"2026-10-20T10:00:00Z"}`,
		"no time":        `{"chest":{"x":1,"y":2,"z":3},"items":{"oak_log":1}}`,
		"unknown field":  `{"chest":{"x":1,"y":2,"z":3},"items":{},"at":"2026-10-20T10:00:00Z","x":1}`,
		"too many kinds": `{"chest":{"x":1,"y":2,"z":3},"items":{` + manyItems(100) + `},"at":"2026-10-20T10:00:00Z"}`,
		"null":           `null`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, NewMemory())
			called := false
			r.api.OnSeen = func(string, Seen) { called = true }
			it := must(t, r.store, "crew-01", KindTask, tpl)
			resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"done","progress":100,"seen":%s}`, it.ID, seen), nil)
			got, _ := r.store.Recent(ctx, "crew-01", 1)
			if resp.StatusCode != 204 || got[0].State != Done || called {
				t.Fatalf("status %d state %s hook called %v", resp.StatusCode, got[0].State, called)
			}
		})
	}
}

func manyItems(n int) string {
	var parts []string
	for i := range n {
		parts = append(parts, fmt.Sprintf(`"item_%c%c":1`, 'a'+rune(i/26), 'a'+rune(i%26)))
	}
	return strings.Join(parts, ",")
}

func TestSeenFromARefusedEventIsDropped(t *testing.T) {
	r := newRig(t, NewMemory())
	called := false
	r.api.OnSeen = func(string, Seen) { called = true }
	other := must(t, r.store, "crew-02", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","seen":{"chest":{"x":1,"y":2,"z":3},"items":{},"at":"2026-10-20T10:00:00Z"}}`, other.ID), nil)
	if resp.StatusCode != 404 || called {
		t.Fatalf("status %d, hook called %v", resp.StatusCode, called)
	}
}

func TestEventBodyCapIs4KiB(t *testing.T) {
	r := newRig(t, NewMemory())
	it := must(t, r.store, "crew-01", KindTask, tpl)
	pad := func(n int) string {
		return fmt.Sprintf(`{"id":%q,"state":"running","reason":%q}`, it.ID, strings.Repeat("a", n))
	}
	if resp := r.do(t, "POST", "/v1/units/crew-01/events", pad(3000), nil); resp.StatusCode != 204 {
		t.Fatalf("3 KiB event: %d", resp.StatusCode)
	}
	if resp := r.do(t, "POST", "/v1/units/crew-01/events", pad(4097), nil); resp.StatusCode != 413 {
		t.Fatalf("over 4 KiB: %d", resp.StatusCode)
	}
}

func TestOnTerminalFiresForJobItemsOnly(t *testing.T) {
	r := newRig(t, NewMemory())
	var fired []Item
	r.api.OnTerminal = func(it Item) { fired = append(fired, it) }
	job, step := uuid.New(), uuid.New()
	stepItem, err := r.store.EnqueueStep(ctx, "crew-01", tpl, "op", job, step)
	if err != nil {
		t.Fatal(err)
	}
	hand := must(t, r.store, "crew-01", KindTask, tpl)
	post := func(id uuid.UUID, state string) {
		r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":%q}`, id, state), nil)
	}
	post(stepItem.ID, "running")
	post(hand.ID, "done")
	if len(fired) != 0 {
		t.Fatalf("fired early or for hand-queued work: %+v", fired)
	}
	post(stepItem.ID, "failed")
	if len(fired) != 1 || fired[0].ID != stepItem.ID || fired[0].State != Failed || *fired[0].JobID != job || *fired[0].StepID != step {
		t.Fatalf("%+v", fired)
	}
}

func TestOnTerminalFiresForATaskCancelledByItsCommand(t *testing.T) {
	r := newRig(t, NewMemory())
	var fired []Item
	r.api.OnTerminal = func(it Item) { fired = append(fired, it) }
	job := uuid.New()
	task, _ := r.store.EnqueueStep(ctx, "crew-01", tpl, "op", job, uuid.New())
	r.store.Next(ctx, "crew-01", "", time.Now())
	_, cmd, _ := r.store.CancelTask(ctx, "crew-01", task.ID, "op")
	r.store.Next(ctx, "crew-01", "", time.Now())
	r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"done"}`, cmd.ID), nil)
	if len(fired) != 1 || fired[0].ID != task.ID || fired[0].State != Cancelled {
		t.Fatalf("%+v", fired)
	}
}

// rle encodes (run, index) pairs the way a unit does.
func rle(pairs ...int) string {
	var b []byte
	for i := 0; i+1 < len(pairs); i += 2 {
		b = binary.AppendUvarint(b, uint64(pairs[i]))
		b = append(b, byte(pairs[i+1]))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestEventBlocksReachTheHook(t *testing.T) {
	r := newRig(t, NewMemory())
	var (
		gotUnit string
		gotID   uuid.UUID
		got     []Blocks
	)
	r.api.OnBlocks = func(u string, id uuid.UUID, b Blocks) { gotUnit, gotID, got = u, id, append(got, b) }
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","progress":100,"blocks":{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air","cobblestone"],"cells":"BAA="}}`, it.ID), nil)
	if resp.StatusCode != 204 || len(got) != 1 || gotUnit != "crew-01" || gotID != it.ID {
		t.Fatalf("status %d, %d observations for %q %s", resp.StatusCode, len(got), gotUnit, gotID)
	}
	b := got[0]
	if b.Min != [3]int32{0, 64, 0} || b.Size != [3]int32{2, 1, 2} ||
		len(b.Palette) != 2 || b.Palette[1] != "cobblestone" || b.Cells != "BAA=" {
		t.Fatalf("blocks = %+v", b)
	}
}

func TestAFullPaletteOf256EntriesIsAnObservation(t *testing.T) {
	// A palette of 256 entries is the widest the index can carry, so the
	// last entry is the one a unit cannot name without a wrap.
	r := newRig(t, NewMemory())
	var got []Blocks
	r.api.OnBlocks = func(_ string, _ uuid.UUID, b Blocks) { got = append(got, b) }
	names := make([]string, 256)
	for i := range names {
		names[i] = fmt.Sprintf(`"b%03d"`, i)
	}
	it := must(t, r.store, "crew-01", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","progress":100,"blocks":{"min":{"x":0,"y":64,"z":0},"size":{"x":1,"y":1,"z":1},"palette":[%s],"cells":"%s"}}`,
		it.ID, strings.Join(names, ","), rle(1, 255)), nil)
	if resp.StatusCode != 204 || len(got) != 1 {
		t.Fatalf("status %d, %d observations", resp.StatusCode, len(got))
	}
	b := got[0]
	if len(b.Palette) != 256 || b.Palette[255] != "b255" || b.Cells != rle(1, 255) {
		t.Fatalf("blocks = %+v", b)
	}
}

func TestMalformedBlocksAreIgnoredButStateApplies(t *testing.T) {
	manyNames := func() string {
		parts := make([]string, 257)
		for i := range parts {
			parts[i] = fmt.Sprintf(`"b%03d"`, i)
		}
		return strings.Join(parts, ",")
	}
	cases := map[string]string{
		"wrong type":        `"chest"`,
		"null":              `null`,
		"no min":            `{"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"BAA="}`,
		"no size":           `{"min":{"x":0,"y":64,"z":0},"palette":["air"],"cells":"BAA="}`,
		"zero axis":         `{"min":{"x":0,"y":64,"z":0},"size":{"x":0,"y":1,"z":2},"palette":["air"],"cells":"BAA="}`,
		"too many cells":    `{"min":{"x":0,"y":64,"z":0},"size":{"x":4097,"y":1,"z":1},"palette":["air"],"cells":"BAA="}`,
		"axis over the cap": `{"min":{"x":0,"y":64,"z":0},"size":{"x":2147483647,"y":2147483647,"z":2147483647},"palette":["air"],"cells":"BAA="}`,
		"empty palette":     `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":[],"cells":"BAA="}`,
		"palette too wide":  `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":[` + manyNames() + `],"cells":"BAA="}`,
		"uppercase name":    `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["Oak"],"cells":"BAA="}`,
		"name too long":     `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["` + strings.Repeat("a", 33) + `"],"cells":"BAA="}`,
		"cells not base64":  `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"###"}`,
		"cells short":       `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"` + rle(2, 0) + `"}`,
		"cells long":        `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"` + rle(5, 0) + `"}`,
		"index outside":     `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"` + rle(1, 3) + `"}`,
		"zero run":          `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"` + rle(0, 0) + `"}`,
		"truncated pair":    `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"` + base64.StdEncoding.EncodeToString([]byte{2}) + `"}`,
		"no cells at all":   `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":""}`,
		"unknown field":     `{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"BAA=","w":1}`,
	}
	for name, blocks := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, NewMemory())
			called := false
			r.api.OnBlocks = func(string, uuid.UUID, Blocks) { called = true }
			it := must(t, r.store, "crew-01", KindTask, tpl)
			resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(`{"id":%q,"state":"done","progress":100,"blocks":%s}`, it.ID, blocks), nil)
			got, _ := r.store.Recent(ctx, "crew-01", 1)
			if resp.StatusCode != 204 || got[0].State != Done || called {
				t.Fatalf("status %d state %s hook called %v", resp.StatusCode, got[0].State, called)
			}
		})
	}
}

func TestBlocksForAnotherUnitsItemAreDropped(t *testing.T) {
	r := newRig(t, NewMemory())
	called := false
	r.api.OnBlocks = func(string, uuid.UUID, Blocks) { called = true }
	other := must(t, r.store, "crew-02", KindTask, tpl)
	resp := r.do(t, "POST", "/v1/units/crew-01/events", fmt.Sprintf(
		`{"id":%q,"state":"done","progress":100,"blocks":{"min":{"x":0,"y":64,"z":0},"size":{"x":2,"y":1,"z":2},"palette":["air"],"cells":"BAA="}}`, other.ID), nil)
	if resp.StatusCode != 404 || called {
		t.Fatalf("status %d, hook called %v", resp.StatusCode, called)
	}
}

func TestAMountedUnitRouteIsGuardedAndPollsAreReported(t *testing.T) {
	r := newRig(t, NewMemory())
	var got [][4]string
	r.api.OnPoll = func(unit, session, phase, degraded string) {
		got = append(got, [4]string{unit, session, phase, degraded})
	}
	r.api.HandleUnit("POST /v1/units/{id}/hello", func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusNoContent)
	})
	for name, c := range map[string]struct {
		unit string
		hdr  map[string]string
		want int
	}{
		"let in":       {"crew-01", nil, 204},
		"wrong token":  {"crew-01", map[string]string{"Authorization": "Bearer nope"}, 401},
		"xff":          {"crew-01", map[string]string{"X-Forwarded-For": "1.2.3.4"}, 404},
		"unknown unit": {"crew-99", nil, 404},
	} {
		if resp := r.do(t, "POST", "/v1/units/"+c.unit+"/hello", "{}", c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, c.want)
		}
	}
	r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", map[string]string{"X-Crew-Session": "aaaaaaaaaaaa", "X-Crew-Phase": "ready", "X-Crew-Degraded": "kit_no_path"})
	if want := [][4]string{{"crew-01", "aaaaaaaaaaaa", "ready", "kit_no_path"}}; !slices.Equal(got, want) {
		t.Errorf("polls = %v", got)
	}
}

func TestADrainingUnitIsHandedOnlyTheReturnAndCommands(t *testing.T) {
	r := newRig(t, NewMemory())
	r.api.Draining = func(string) bool { return true }
	r.api.Signal = func(string) string { return "drain" }
	must(t, r.store, "crew-01", KindTask, tpl)
	ret := must(t, r.store, "crew-01", KindTask, json.RawMessage(`{"template":"return_inventory","chests":[{"x":1,"y":2,"z":3}]}`))
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil)
	if got := resp.Header.Get("X-Crew-Drain"); got != "drain" {
		t.Errorf("an answer with work says %q", got)
	}
	if got := readBody(t, resp); !strings.Contains(got, ret.ID.String()) {
		t.Fatalf("handed %s, want the return", got)
	}
	if resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("handed an ordinary task: %d", resp.StatusCode)
	}
}

func TestAChangedDrainSignalIsAnsweredAtOnce(t *testing.T) {
	r := newRig(t, NewMemory())
	var word atomic.Value
	word.Store("off")
	r.api.Signal = func(string) string { return word.Load().(string) }
	go func() {
		time.Sleep(200 * time.Millisecond)
		word.Store("leave")
		r.api.Wake("crew-01")
	}()
	start := time.Now()
	resp := r.do(t, "GET", "/v1/units/crew-01/work?wait=10s", "", nil)
	if got := resp.Header.Get("X-Crew-Drain"); got != "leave" || time.Since(start) > 5*time.Second {
		t.Fatalf("said %q after %v", got, time.Since(start))
	}
	// Said once, the same word waits out the poll.
	start = time.Now()
	r.do(t, "GET", "/v1/units/crew-01/work?wait=1s", "", nil)
	if time.Since(start) < 900*time.Millisecond {
		t.Error("an unchanged signal cut the poll short")
	}
}
