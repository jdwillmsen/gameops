package offboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

// API serves what an operator does about taking a unit out of service.
type API struct {
	Tracker *lifecycle.Tracker
	Chests  func(ctx context.Context, world string) ([]Chest, error)
	// Wake ends the unit's held poll, which carries the new signal.
	Wake func(unit string)
	Log  *logging.Logger
}

// MountOperator registers the routes. The gate turns away anyone not signed
// in, and a post without its request header.
func (a *API) MountOperator(mux *http.ServeMux, g work.Gate) {
	route := func(pattern, action string, do func(r *http.Request, unit lifecycle.Record, op string) error) {
		mux.Handle(pattern, g.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			op, _ := g.Operator(r)
			unit, ok := a.Tracker.Get(r.PathValue("id"))
			if !ok {
				reply(w, http.StatusNotFound, "no such unit")
				return
			}
			if err := do(r, unit, op.ID); err != nil {
				refuse(w, err)
				return
			}
			if a.Log != nil {
				a.Log.Info("unit_"+action, logging.Fields{"unit": unit.ID, "operator": op.ID})
			}
			if a.Wake != nil {
				a.Wake(unit.ID)
			}
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusAccepted)
		})))
	}
	route("POST /v1/units/{id}/drain", "drain", a.drain)
	route("POST /v1/units/{id}/undrain", "undrain", func(_ *http.Request, u lifecycle.Record, _ string) error {
		return a.Tracker.Undrain(u.ID, time.Now())
	})
	route("POST /v1/units/{id}/retry", "retry", func(_ *http.Request, u lifecycle.Record, _ string) error {
		return a.Tracker.Retry(u.ID, time.Now())
	})
	route("POST /v1/units/{id}/offboard/abandon-return", "abandon_return", func(_ *http.Request, u lifecycle.Record, op string) error {
		return a.Tracker.AbandonReturn(u.ID, op, time.Now())
	})
}

var (
	errCannotDrain = errors.New("this unit's build does not report that it can be drained")
	errNoChest     = errors.New("this unit's world has no return chest")
)

// drain refuses what could not be finished, rather than leaving a unit out of
// work with nowhere to put its items.
func (a *API) drain(r *http.Request, u lifecycle.Record, op string) error {
	if u.Draining() != nil {
		return nil
	}
	if !u.Capable(lifecycle.CapabilityDrain) {
		return errCannotDrain
	}
	chests, err := a.Chests(r.Context(), u.World)
	if err != nil {
		return err
	}
	if len(chests) == 0 {
		return errNoChest
	}
	return a.Tracker.Drain(u.ID, op, time.Now())
}

func refuse(w http.ResponseWriter, err error) {
	status, msg := http.StatusServiceUnavailable, "unavailable"
	for _, known := range []error{errCannotDrain, errNoChest, lifecycle.ErrOffboarding,
		lifecycle.ErrNotFailed, lifecycle.ErrAwaitsReturn} {
		if errors.Is(err, known) {
			status, msg = http.StatusConflict, known.Error()
		}
	}
	reply(w, status, msg)
}

func reply(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
