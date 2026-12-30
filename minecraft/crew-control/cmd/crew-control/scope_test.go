package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

func TestUnitRoutesOfAHiddenUnitAreNotFound(t *testing.T) {
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"http://127.0.0.1:1"},{"id":"crew-02","name":"Basalt","url":"http://127.0.0.1:1","world":"beta"}]`)
	if err != nil {
		t.Fatal(err)
	}
	view := (&scope.Source{
		Worlds: func() []scope.World { return []scope.World{{ID: "crew-lab"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			// crew-03 has left the roster; only its history says where it was.
			if id == "crew-03" {
				return "beta", true
			}
			u, ok := units.Get(id)
			return u.World, ok
		},
	}).Of
	h := hideUnits(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }), units, view)
	for path, want := range map[string]int{
		"/units/crew-01/camera":     200,
		"/units/crew-02/camera":     404,
		"/units/crew-02/v1/state":   404,
		"/units/Basalt/v1/state":    404,
		"/units/crew-02/detail":     404,
		"/v1/units/crew-02/explain": 404,
		"/v1/units/crew-01/explain": 200,
		// A removed unit's history says it was private; one nothing knows is
		// taken for the default world, and its rows are filtered one by one.
		"/v1/units/crew-03/explain": 404,
		"/v1/units/crew-09/explain": 200,
		"/v1/units/crew-02/hello":   200,
		"/v1/squads":                200,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}
