package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

// MaxDrop is how many units may be on their way out at once. A unit counts from
// when the declaration drops it until it is retired, so that a bad render or a
// rollback cannot retire the fleet, in one change or in several close together.
const MaxDrop = 3

// leaving is the units whose work declared would fail: those it lacks that are
// served, were served since start, or that history has as not retired, and
// those it moves to another world. serving is nil when nothing was served
// before declared.
func (r *Registry) leaving(declared, serving *Snapshot) []string {
	worlds := maps.Clone(r.served)
	if worlds == nil {
		worlds = map[string]string{}
	}
	if serving != nil {
		for _, u := range serving.Roster.Units() {
			if worlds[u.ID] == "" {
				worlds[u.ID] = worldOf(serving, u)
			}
		}
	}
	r.histMu.Lock()
	defer r.histMu.Unlock()
	for id, h := range r.history {
		if _, ok := worlds[id]; !ok && !h.Retired {
			worlds[id] = ""
		}
	}
	var gone []string
	for id, world := range worlds {
		u, ok := declared.Roster.Get(id)
		if !r.history[id].Retired && (!ok || (world != "" && u.World != world)) {
			gone = append(gone, id)
		}
	}
	slices.Sort(gone)
	return gone
}

func worldOf(snap *Snapshot, u roster.Unit) string {
	if snap.impliedWorld {
		return ""
	}
	return u.World
}

func (r *Registry) refuseDrop(gone []string, effect string) {
	r.refuseWith(fmt.Errorf("the declaration drops or moves to another world %d units (%s), and at most %d may at once",
		len(gone), strings.Join(gone, ", "), MaxDrop), logging.Fields{"units": gone, "effect": effect})
}
