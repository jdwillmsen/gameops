package auth

import (
	"net/http"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

// BodyTimeout is how long a request has to deliver its body. The bodies are a
// few kilobytes and are sent in one go once the client has them, so this is far
// more than a slow phone needs; a passkey prompt happens between two requests
// and takes nothing from it.
const BodyTimeout = 30 * time.Second

// BoundBodies gives the body of every request next serves d to arrive, unless
// exempt says otherwise. It is set per request because a server-wide read
// timeout would also cut the status streams and the camera websocket.
//
// Nothing has to lift it: net/http clears the deadline once a body has been
// read to its end. Until then it also bounds the draining of a body that a
// handler never read.
func BoundBodies(next http.Handler, d time.Duration, log *logging.Logger, exempt func(*http.Request) bool) http.Handler {
	var unavailable sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// With no body the server is already watching the connection, and a
		// deadline would end the request's context instead.
		if r.Body != nil && r.Body != http.NoBody && (exempt == nil || !exempt(r)) {
			if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(d)); err != nil {
				// Said once: a writer wrapped so that it hides the connection
				// would otherwise switch the limit off with nothing to show
				// for it.
				unavailable.Do(func() {
					if log != nil {
						log.Warn("body_deadline_unavailable", logging.Fields{"error": err.Error()})
					}
				})
			}
		}
		next.ServeHTTP(w, r)
	})
}
