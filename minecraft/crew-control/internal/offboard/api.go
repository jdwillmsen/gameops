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
	// Waiting is what a unit's drain is waiting on, when anything knows.
	Waiting func(unit string) string
	Chests  func(ctx context.Context, world string) ([]Chest, error)
	Holding func(unit string) (Holding, bool)
	// Wake ends the unit's held poll, which carries the new signal.
	Wake func(unit string)
	// Fighting reports a unit in a duel, which is not drained until it ends.
	Fighting func(unit string) bool
	// Retiring reports a unit the registry still marks retire. Undrain is
	// refused while that is so, or the next step would start the drain again.
	Retiring func(unit string) bool
	Log      *logging.Logger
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
	// Why a drain is stuck can quote a unit, so it is for operators only.
	mux.HandleFunc("GET /v1/units/{id}/drain", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := g.Operator(r); !ok {
			reply(w, http.StatusUnauthorized, "signed_out")
			return
		}
		a.status(w, r)
	})
	route("POST /v1/units/{id}/drain", "drain", a.drain)
	route("POST /v1/units/{id}/undrain", "undrain", func(_ *http.Request, u lifecycle.Record, _ string) error {
		if a.Retiring != nil && a.Retiring(u.ID) {
			return errRetiring
		}
		return a.Tracker.Undrain(u.ID, time.Now())
	})
	route("POST /v1/units/{id}/unpark", "unpark", func(_ *http.Request, u lifecycle.Record, _ string) error {
		if a.Retiring != nil && a.Retiring(u.ID) {
			return errRetiring
		}
		if u.Parked && a.Holding != nil {
			if h, ok := a.Holding(u.ID); ok && h.Known && !h.Empty {
				return lifecycle.ErrItemsHeld
			}
		}
		return a.Tracker.Unpark(u.ID, time.Now())
	})
	route("POST /v1/units/{id}/retry", "retry", func(_ *http.Request, u lifecycle.Record, _ string) error {
		return a.Tracker.Retry(u.ID, time.Now())
	})
	route("POST /v1/units/{id}/offboard/abandon-return", "abandon_return", func(_ *http.Request, u lifecycle.Record, op string) error {
		return a.Tracker.AbandonReturn(u.ID, op, a.carried(u.ID), time.Now())
	})
}

// carried names what a unit reports having on it, empty when nothing knows.
func (a *API) carried(unit string) string {
	if a.Holding == nil {
		return ""
	}
	h, _ := a.Holding(unit)
	return h.Items
}

// Status is where a unit's drain has got to.
type Status struct {
	Unit        string          `json:"unit"`
	State       lifecycle.State `json:"state"`
	ReasonCode  string          `json:"reason_code,omitempty"`
	Draining    bool            `json:"draining"`
	CanDrain    bool            `json:"can_drain"`
	RequestedBy string          `json:"requested_by,omitempty"`
	RequestedAt time.Time       `json:"requested_at,omitzero"`
	Deadline    time.Time       `json:"deadline,omitzero"`
	Offboarding bool            `json:"offboarding,omitempty"`
	Returned    bool            `json:"returned,omitempty"`
	Tries       int             `json:"tries,omitempty"`
	AbandonedBy string          `json:"abandoned_by,omitempty"`
	Waiting     string          `json:"waiting,omitempty"`
	LastReturn  string          `json:"last_return,omitempty"`
	// Carried is what the unit reports having on it, and Left what it had when
	// its return was given up on.
	Carried       string `json:"carried,omitempty"`
	Left          string `json:"left,omitempty"`
	ReadyToRemove bool   `json:"ready_to_remove"`
	// GridUnchecked says the unit is not reporting its crafting grids, so a
	// drain cannot tell whether they hold anything.
	GridUnchecked bool `json:"grid_unchecked,omitempty"`
}

func (a *API) status(w http.ResponseWriter, r *http.Request) {
	u, ok := a.Tracker.Get(r.PathValue("id"))
	if !ok {
		reply(w, http.StatusNotFound, "no such unit")
		return
	}
	s := Status{Unit: u.ID, State: u.State, ReasonCode: u.Reason, CanDrain: u.Capable(lifecycle.CapabilityDrain)}
	if d := u.Draining(); d != nil {
		s.Draining, s.RequestedBy, s.RequestedAt, s.Deadline = true, d.By, d.At, d.At.Add(DrainLimit)
		s.Offboarding, s.Returned, s.Tries, s.AbandonedBy, s.LastReturn = d.Offboarding, d.Returned, d.Tries, d.AbandonedBy, d.LastReturn
		s.ReadyToRemove = u.Parked
		s.Left = d.Left
		if u.State == lifecycle.Failed {
			s.Carried = a.carried(u.ID)
		}
		s.Waiting = d.Stuck
		if s.Waiting == "" && a.Waiting != nil && !u.Parked {
			s.Waiting = a.Waiting(u.ID)
		}
	}
	if a.Holding != nil && (s.CanDrain || s.Draining) {
		h, _ := a.Holding(u.ID)
		s.GridUnchecked = h.GridUnchecked
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s)
}

var (
	errCannotDrain = errors.New("this unit's build does not report that it can be drained")
	errNoChest     = errors.New("this unit's world has no return chest")
	errInDuel      = errors.New("this unit is in a duel: drain it when the duel is over")
	errRetiring    = errors.New("take retire off in the registry first")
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
	// Last, since a duel can start while the chests are read, and its set-up
	// clears what its fighters hold.
	if a.Fighting != nil && a.Fighting(u.ID) {
		return errInDuel
	}
	return a.Tracker.Drain(u.ID, op, time.Now())
}

func refuse(w http.ResponseWriter, err error) {
	status, msg := http.StatusServiceUnavailable, "unavailable"
	for _, known := range []error{errCannotDrain, errNoChest, errInDuel, errRetiring, lifecycle.ErrOffboarding,
		lifecycle.ErrNotFailed, lifecycle.ErrAwaitsReturn, lifecycle.ErrNotParked, lifecycle.ErrRetired,
		lifecycle.ErrReturnAbandoned, lifecycle.ErrItemsHeld} {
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
