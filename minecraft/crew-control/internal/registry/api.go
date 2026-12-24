package registry

import (
	"encoding/json"
	"net/http"
)

type unitCounts struct {
	Total  int `json:"total"`
	Online int `json:"online"`
}

type worldView struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Kind  string     `json:"kind"`
	Units unitCounts `json:"units"`
}

// MountWorlds serves the worlds list. It is public, so it carries no server
// address, level or place, and a world for operators is left out for anyone
// else. online is the ids of the units the last poll reached.
func (r *Registry) MountWorlds(mux *http.ServeMux, signedIn func(*http.Request) bool, online func() map[string]bool) {
	mux.HandleFunc("GET /v1/worlds", func(w http.ResponseWriter, req *http.Request) {
		snap, up, member := r.Snapshot(), online(), signedIn(req)
		out := []worldView{}
		for _, wd := range snap.Worlds {
			if wd.Visibility == VisibilityOperators && !member {
				continue
			}
			v := worldView{ID: wd.ID, Name: wd.Name, Kind: wd.Kind}
			for _, u := range snap.Roster.Units() {
				if u.World != wd.ID {
					continue
				}
				v.Units.Total++
				if up[u.ID] {
					v.Units.Online++
				}
			}
			out = append(out, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(out)
	})
}
