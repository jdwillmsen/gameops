package explorer

import (
	"net/http"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
)

// Units is the lifecycle's record of units.
type Units interface {
	Started() bool
	List(retired bool) []lifecycle.Record
}

// unitName lists its fields one by one so that nothing added to a lifecycle
// record reaches the console unasked.
type unitName struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Retired bool   `json:"retired"`
}

// unitNames lets history views name units that are no longer declared, which
// the status stream does not carry.
func (a *API) unitNames(w http.ResponseWriter, r *http.Request) {
	s := a.Scope.Of(r)
	if a.Units == nil || !a.Units.Started() {
		fail(w, http.StatusServiceUnavailable, "lifecycle not ready")
		return
	}
	out := []unitName{}
	// A unit dropped from the declaration is not listed until it retires.
	for _, r := range a.Units.List(true) {
		if !s.World(r.World) {
			continue
		}
		out = append(out, unitName{ID: r.ID, Name: r.Name, Retired: r.State == lifecycle.Retired})
	}
	reply(w, http.StatusOK, out)
}
