package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/anon"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

const historyPath = "/v1/units/crew-01/lifecycle?limit=50"

// cacheRig serves one unit whose history has a transition in its own world
// and an older one in "old-world". A request with the operator header is
// signed in.
type cacheRig struct {
	mux    *http.ServeMux
	reads  atomic.Int32
	fail   atomic.Bool
	limit  atomic.Int32
	hidden map[string]bool
	world  string
}

func newCacheRig(t *testing.T) *cacheRig {
	t.Helper()
	s := newSim(t)
	s.tr = New(nil)
	s.tr.Restore(nil, s.now.Add(-provisionBudget))
	s.run(time.Minute, inWorld)
	rig := &cacheRig{mux: http.NewServeMux(), hidden: map[string]bool{}, world: s.units[0].World}
	signed := func(r *http.Request) bool { return r.Header.Get("X-Operator") != "" }
	history := func(_ context.Context, q events.Query) (events.Page, error) {
		rig.reads.Add(1)
		rig.limit.Store(int32(q.Limit))
		// Long enough for a concurrent burst to pile up behind one read.
		time.Sleep(10 * time.Millisecond)
		if rig.fail.Load() {
			return events.Page{}, errors.New("down")
		}
		return events.Page{
			Events: []events.Event{
				Event(Change{Unit: "crew-01", World: rig.world, To: Ready, At: s.now, SessionID: "new1"}),
				Event(Change{Unit: "crew-01", World: "old-world", To: Ready, At: s.now, SessionID: "old0"}),
			},
			Next: &events.Cursor{At: s.now, ID: 1},
		}, nil
	}
	(&API{Tracker: s.tr, History: history, Visible: func(r *http.Request, w string) bool {
		return signed(r) || !rig.hidden[w]
	}}).Mount(rig.mux, anon.GateFunc(func(r *http.Request) (auth.Operator, bool) {
		return auth.Operator{}, signed(r)
	}))
	return rig
}

func (rig *cacheRig) get(path string, operator bool) (int, string) {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if operator {
		r.Header.Set("X-Operator", "1")
	}
	w := httptest.NewRecorder()
	rig.mux.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (rig *cacheRig) wantReads(t *testing.T, n int32) {
	t.Helper()
	if got := rig.reads.Load(); got != n {
		t.Errorf("reads = %d, want %d", got, n)
	}
}

func TestEqualVisitorRequestsCostOneRead(t *testing.T) {
	rig := newCacheRig(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if code, body := rig.get(historyPath, false); code != http.StatusOK || !strings.Contains(body, "new1") {
				t.Errorf("history = %d %s", code, body)
			}
		})
	}
	wg.Wait()
	rig.wantReads(t, 1)
}

func TestVisitorsCannotDodgeTheCache(t *testing.T) {
	rig := newCacheRig(t)
	for i := 1; i <= 200; i++ {
		code, body := rig.get(fmt.Sprintf("/v1/units/crew-01/lifecycle?limit=%d", i), false)
		if code != http.StatusOK || strings.Contains(body, `"next"`) {
			t.Fatalf("limit=%d = %d %s", i, code, body)
		}
	}
	for i := 1; i <= 200; i++ {
		c := events.EncodeCursor(events.Cursor{At: time.Unix(int64(i), 0), ID: int64(i)})
		if code, body := rig.get(historyPath+"&cursor="+c, false); code != http.StatusBadRequest {
			t.Fatalf("cursor %d = %d %s", i, code, body)
		}
	}
	rig.wantReads(t, 1)
	if got := rig.limit.Load(); got != 50 {
		t.Errorf("limit read = %d", got)
	}
}

func TestOperatorAndVisitorAnswersDoNotMix(t *testing.T) {
	rig := newCacheRig(t)
	rig.hidden["old-world"] = true
	// The operator asks first: nothing of it may be kept for a visitor.
	if _, body := rig.get(historyPath, true); !strings.Contains(body, "old0") || !strings.Contains(body, `"next"`) {
		t.Errorf("operator = %s", body)
	}
	for range 2 {
		if _, body := rig.get(historyPath, false); strings.Contains(body, "old0") || strings.Contains(body, `"next"`) {
			t.Errorf("visitor = %s", body)
		}
	}
	rig.wantReads(t, 2)
	if _, body := rig.get("/v1/units/crew-01/lifecycle?limit=1", true); !strings.Contains(body, "old0") {
		t.Errorf("operator after visitor = %s", body)
	}
	if got := rig.limit.Load(); got != 1 {
		t.Errorf("operator limit read = %d", got)
	}
	rig.wantReads(t, 3)
}

func TestCachedHistoryFollowsVisibility(t *testing.T) {
	rig := newCacheRig(t)
	if _, body := rig.get(historyPath, false); !strings.Contains(body, "old0") {
		t.Errorf("history = %s", body)
	}
	rig.hidden["old-world"] = true
	if _, body := rig.get(historyPath, false); strings.Contains(body, "old0") || !strings.Contains(body, "new1") {
		t.Errorf("after the old world was hidden = %s", body)
	}
	rig.hidden[rig.world] = true
	if code, body := rig.get(historyPath, false); code != http.StatusNotFound {
		t.Errorf("after the unit was hidden = %d %s", code, body)
	}
	rig.wantReads(t, 1)
}

func TestFailedReadIsNotCached(t *testing.T) {
	rig := newCacheRig(t)
	rig.fail.Store(true)
	if code, _ := rig.get(historyPath, false); code != http.StatusServiceUnavailable {
		t.Errorf("failed read = %d", code)
	}
	rig.fail.Store(false)
	for range 2 {
		if code, body := rig.get(historyPath, false); code != http.StatusOK {
			t.Errorf("after recovery = %d %s", code, body)
		}
	}
	rig.wantReads(t, 2)
}
