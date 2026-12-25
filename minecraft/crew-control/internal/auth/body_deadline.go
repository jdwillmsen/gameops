package auth

import (
	"net/http"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

// bodyTimeout is how long an operator or sign-in POST has to deliver its body.
// The bodies are a few kilobytes and are sent in one go once the browser has
// them, so this is far more than a slow phone needs; a passkey prompt happens
// between two requests and takes nothing from it.
const bodyTimeout = 30 * time.Second

// boundBody gives r's body that long to arrive. It is set per request because
// a server-wide read timeout would also cut the status streams and the camera
// websocket.
//
// Nothing has to lift it: net/http clears the deadline once a body has been
// read to its end. Until then it also bounds the draining of a body that a
// refused request never read.
func (a *Auth) boundBody(w http.ResponseWriter, r *http.Request) {
	// With no body the server is already watching the connection, and a
	// deadline would end the request's context instead.
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	d := a.bodyTimeout
	if d == 0 {
		d = bodyTimeout
	}
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(d)); err != nil {
		// Said once: a writer wrapped so that it hides the connection would
		// otherwise switch the limit off with nothing to show for it.
		a.noDeadline.Do(func() {
			if a.log != nil {
				a.log.Warn("body_deadline_unavailable", logging.Fields{"error": err.Error()})
			}
		})
	}
}

// bounded is boundBody for a route that reads its body with readBody.
func (a *Auth) bounded(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.boundBody(w, r)
		h(w, r)
	}
}
