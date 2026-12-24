package appearance

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
)

const maxBody = 1 << 10

// Gate is the console's sign-in. Require must also enforce the rule against
// cross-site POSTs.
type Gate interface {
	Operator(r *http.Request) (auth.Operator, bool)
	Require(h http.Handler) http.Handler
}

// Mount registers the routes. An operator reads and writes only their own
// choice: the id comes from the session, never from the request.
func Mount(mux *http.ServeMux, store *Store, gate Gate, log *logging.Logger) {
	mux.HandleFunc("GET /v1/appearance", func(w http.ResponseWriter, r *http.Request) {
		op, ok := gate.Operator(r)
		if !ok {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "signed_out"})
			return
		}
		v, saved, err := store.Get(op.ID)
		if err != nil {
			unavailable(w, log, err)
			return
		}
		out := map[string]*Settings{"appearance": nil}
		if saved {
			out["appearance"] = &v
		}
		reply(w, http.StatusOK, out)
	})
	mux.Handle("POST /v1/appearance", gate.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, ok := gate.Operator(r)
		if !ok {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "signed_out"})
			return
		}
		var v Settings
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF || !v.valid() {
			reply(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
			return
		}
		if err := store.Put(op.ID, v); err != nil {
			unavailable(w, log, err)
			return
		}
		reply(w, http.StatusOK, map[string]*Settings{"appearance": &v})
	})))
}

func unavailable(w http.ResponseWriter, log *logging.Logger, err error) {
	log.Error("appearance_store_failed", logging.Fields{"error": err.Error()})
	reply(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
