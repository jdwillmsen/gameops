package main

import (
	"net/http"
	"path"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
)

// unitWorld is the world a unit is declared in, or for one no longer declared
// the world its lifecycle last recorded.
func unitWorld(units *registry.Registry, life *lifecycle.Tracker) func(string) (string, bool) {
	return func(id string) (string, bool) {
		if u, ok := units.Snapshot().Roster.Get(id); ok {
			return u.World, true
		}
		r, ok := life.Get(id)
		return r.World, ok
	}
}

func scopeSource(units *registry.Registry, life *lifecycle.Tracker, signed func(*http.Request) bool) *scope.Source {
	return &scope.Source{
		Worlds: func() []scope.World {
			snap := units.Snapshot()
			out := make([]scope.World, len(snap.Worlds))
			for i, w := range snap.Worlds {
				out[i] = scope.World{ID: w.ID, Private: w.Visibility != registry.VisibilityPublic}
			}
			return out
		},
		UnitWorld: unitWorld(units, life),
		Signed:    signed,
	}
}

// hideUnits answers 404 for the reads named after one unit when that unit is
// out of the request's scope. The unit-facing routes beside them carry a
// token and are left alone.
func hideUnits(next http.Handler, units roster.View, view scope.Func) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ""
		if rest, ok := strings.CutPrefix(r.URL.Path, "/units/"); ok {
			id, _, _ = strings.Cut(rest, "/")
		} else if rest, ok := strings.CutPrefix(r.URL.Path, "/v1/units/"); ok && path.Base(rest) == "explain" {
			id, _, _ = strings.Cut(rest, "/")
		}
		if id != "" {
			// Checked whether or not the roster knows it: a unit that has left
			// the roster still has a history.
			if u, ok := units.Resolve(id); ok {
				id = u.ID
			}
			if !view.Of(r).Unit(id) {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
