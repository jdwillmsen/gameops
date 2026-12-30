package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

type failing struct {
	chestclaim.Store
	err error
}

func (f failing) Begin(context.Context, chestclaim.Visit, time.Time, []string) (chestclaim.Grant, error) {
	return chestclaim.Grant{}, f.err
}
func (f failing) End(context.Context, chestclaim.Visit, time.Time, []string, chestclaim.Report) error {
	return f.err
}

func handlerFor(s chestclaim.Store) *chestclaim.Handler {
	return &chestclaim.Handler{
		Store: func() chestclaim.Store { return s },
		World: func(unit string) (string, bool) { return "crew-lab", strings.HasPrefix(unit, "crew-") },
		Gone:  func(string) []string { return nil },
		Now:   time.Now,
	}
}

func post(h func(http.ResponseWriter, *http.Request, string), unit, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), unit)
	return w
}

func began(t *testing.T, w *httptest.ResponseRecorder) chestclaim.BeginResponse {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var out chestclaim.BeginResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const visit = `{"chest":{"x":1,"y":64,"z":1}}`

func TestHandlerLeasesAndTellsTheFloor(t *testing.T) {
	h := handlerFor(chestclaim.NewMemory())
	first := began(t, post(h.Begin, "crew-01", visit))
	if got := first; got.Protection != chestclaim.ProtectionOn || got.Busy || got.TTLSeconds != 90 || got.Visit == "" {
		t.Fatalf("begin = %+v", got)
	}
	if got := began(t, post(h.Begin, "crew-02", visit)); !got.Busy {
		t.Fatalf("second begin = %+v, want busy", got)
	}
	end := `{"chest":{"x":1,"y":64,"z":1},"visit":"` + first.Visit + `","stored":{"coal":5},"keep":{"coal":8}}`
	for range 2 {
		if w := post(h.End, "crew-01", end); w.Code != http.StatusOK || w.Body.String() != "{}\n" {
			t.Fatalf("end %d %q", w.Code, w.Body)
		}
	}
	if got := began(t, post(h.Begin, "crew-02", visit)); got.Floor["coal"] != 5 {
		t.Fatalf("floor = %v", got.Floor)
	}
}

func TestHandlerSaysOffOnlyWhenNoClaimCanExist(t *testing.T) {
	h := handlerFor(failing{err: chestclaim.ErrOff})
	if got := began(t, post(h.Begin, "crew-01", visit)); got.Protection != chestclaim.ProtectionOff {
		t.Fatalf("begin = %+v", got)
	}
	if w := post(h.End, "crew-01", visit); w.Code != http.StatusOK {
		t.Fatalf("end with no tables = %d", w.Code)
	}
	for name, h := range map[string]*chestclaim.Handler{
		"a failing database": handlerFor(failing{err: errors.New("down")}),
		"no database yet":    handlerFor(nil),
	} {
		for route, f := range map[string]func(http.ResponseWriter, *http.Request, string){"begin": h.Begin, "end": h.End} {
			w := post(f, "crew-01", visit)
			if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), chestclaim.ProtectionOff) {
				t.Errorf("%s, %s: %d %s", name, route, w.Code, w.Body)
			}
		}
	}
}

func TestHandlerRefusesBadReports(t *testing.T) {
	h := handlerFor(chestclaim.NewMemory())
	for _, body := range []string{``, `{}`, `{"chest":{"x":1,"y":900,"z":1}}`, visit + `{}`} {
		if w := post(h.Begin, "crew-01", body); w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d", body, w.Code)
		}
	}
	if w := post(h.Begin, "stranger", visit); w.Code != http.StatusNotFound {
		t.Errorf("unknown unit: %d", w.Code)
	}
}
