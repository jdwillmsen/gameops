package main

import (
	"net"
	"net/http"
	"path"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
)

// bodyTimeout is a variable so that tests need not wait it out.
var bodyTimeout = auth.BodyTimeout

// serve runs srv on ln with every request given to its handler: Go would
// otherwise answer OPTIONS * itself, and read that body with no limit.
func serve(srv *http.Server, ln net.Listener) error {
	srv.DisableGeneralOptionsHandler = true
	return srv.Serve(ln)
}

// untimedRoutes are the patterns only a unit calls, which take their bodies at the
// unit's pace. One left out of here is still served, with the limit.
var untimedRoutes = map[string]bool{
	"GET /v1/units/{id}/work":         true,
	"POST /v1/units/{id}/events":      true,
	"POST /v1/units/{id}/unit-events": true,
	"POST /v1/units/{id}/hello":       true,
	"POST /v1/units/{id}/phase":       true,
	"POST /v1/units/{id}/chest/begin": true,
	"POST /v1/units/{id}/chest/end":   true,
	"POST /v1/units/{id}/chest/keep":  true,
	"POST /v1/squads/{id}/hello":      true,
	"POST /v1/squads/{id}/status":     true,
	"POST /v1/squads/{id}/callout":    true,
	"GET /v1/squads/{id}/orders":      true,
	"GET /v1/squads/{id}/profile":     true,
	"PUT /v1/squads/{id}/profile":     true,
	"GET /v1/squads/{id}/duel":        true,
	"PUT /v1/squads/{id}/duel":        true,
}

// unitCall reports whether r is a unit calling one of its routes.
func unitCall(mux *http.ServeMux) func(*http.Request) bool {
	return func(r *http.Request) bool {
		// A unit is inside the cluster; its routes refuse whatever came
		// through the ingress, so such a request is nobody's report.
		if r.Header.Get("X-Forwarded-For") != "" {
			return false
		}
		// The mux answers an unclean path with a redirect, naming the pattern
		// it redirects to.
		if p := r.URL.EscapedPath(); p != path.Clean(p) {
			return false
		}
		_, pattern := mux.Handler(r)
		return untimedRoutes[pattern]
	}
}
