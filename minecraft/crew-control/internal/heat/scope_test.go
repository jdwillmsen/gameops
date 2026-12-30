package heat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

type signedIn struct{}

func (signedIn) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{ID: "o"}, true }

func TestHeatmapNeedsOneWorld(t *testing.T) {
	s := New()
	now := time.Now()
	s.Add("crew-01", now, 4, 4, false)
	s.Add("crew-02", now, 400, 400, false)
	src := &scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Test-Auth") == "yes" },
	}
	s.Scope = src.Of
	mux := http.NewServeMux()
	s.MountOperator(mux, signedIn{}, func(string) bool { return true })
	ask := func(q string) (int, string) {
		req := httptest.NewRequest("GET", "/v1/heatmap?"+q, nil)
		req.Header.Set("X-Test-Auth", "yes")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, body := ask(""); code != http.StatusBadRequest {
		t.Errorf("every world = %d %s", code, body)
	}
	if code, body := ask("world=alpha"); code != 200 || !strings.Contains(body, `"cells":[[1,1,1]]`) || !strings.Contains(body, `"samples":1`) {
		t.Errorf("alpha = %d %s", code, body)
	}
}

// A unit that changes world must not leave its old cells on the new one's map.
func TestAMovedUnitLosesItsOldCells(t *testing.T) {
	s := New()
	now := time.Now()
	at := func(world string, x float32) fakeSrc {
		return fakeSrc{pos: []telemetry.Position{{ID: "crew-01", World: world, X: x, Z: x, Known: true}}, st: []telemetry.Status{{ID: "crew-01", Online: true}}}
	}
	s.Sample(at("alpha", 4), now)
	s.Sample(at("beta", 400), now.Add(time.Second))
	g := s.Query("", Position, "1h", now.Add(2*time.Second))
	if len(g.Cells) != 1 || g.Cells[0][0] != 100 {
		t.Errorf("cells = %v", g.Cells)
	}
}
