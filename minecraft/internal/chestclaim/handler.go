package chestclaim

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	maxBody = 8 << 10

	// Far past any world's border; only there to keep an id a sane length.
	maxAcross  = 30_000_000
	minY, maxY = -64, 320
)

type BeginRequest struct {
	Chest *Pos `json:"chest"`
}

type BeginResponse struct {
	Protection string         `json:"protection"`
	Busy       bool           `json:"busy,omitempty"`
	TTLSeconds int            `json:"ttl_s,omitempty"`
	Visit      string         `json:"visit,omitempty"`
	Floor      map[string]int `json:"floor,omitempty"`
}

type EndRequest struct {
	Chest *Pos `json:"chest"`
	Report
}

// KeepRequest is a unit saying the most it protects of each item.
type KeepRequest struct {
	Keep map[string]int `json:"keep"`
}

// Handler serves the unit routes. It takes the unit already
// authenticated, and decides its world itself: a unit cannot name another's.
type Handler struct {
	// Store is nil while the database is away.
	Store func() Store
	World func(unit string) (string, bool)
	// Gone lists the retired units of a world, whose claims no longer count.
	Gone func(world string) []string
	Now  func() time.Time
	// Failed reports a store error, and once for each unit that it has reached
	// its bound of claims. It is given no position.
	Failed func(unit string, err error)
	// full holds the units already reported at their bound.
	full sync.Map
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Unknown fields are ignored, so that a newer unit is still served.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(into); err != nil {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

func (h *Handler) known(w http.ResponseWriter, unit string) (string, Store, bool) {
	world, ok := h.World(unit)
	if !ok {
		http.Error(w, "unknown unit", http.StatusNotFound)
		return "", nil, false
	}
	s := h.Store()
	if s == nil {
		http.Error(w, "claims unavailable", http.StatusServiceUnavailable)
		return "", nil, false
	}
	return world, s, true
}

func (h *Handler) visit(w http.ResponseWriter, unit string, chest *Pos) (Visit, Store, bool) {
	if chest == nil || chest.X < -maxAcross || chest.X > maxAcross || chest.Z < -maxAcross || chest.Z > maxAcross ||
		chest.Y < minY || chest.Y > maxY {
		http.Error(w, "bad report", http.StatusBadRequest)
		return Visit{}, nil, false
	}
	world, s, ok := h.known(w, unit)
	return Visit{World: world, Chest: deref(chest), Unit: unit}, s, ok
}

func (h *Handler) fail(w http.ResponseWriter, unit string, err error) {
	if h.Failed != nil {
		h.Failed(unit, err)
	}
	http.Error(w, "claims unavailable", http.StatusServiceUnavailable)
}

func deref(p *Pos) Pos {
	if p == nil {
		return Pos{}
	}
	return *p
}

func (h *Handler) Begin(w http.ResponseWriter, r *http.Request, unit string) {
	w.Header().Set(RouteHeader, "1")
	var in BeginRequest
	if !read(w, r, &in) {
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	}
	v, s, ok := h.visit(w, unit, in.Chest)
	if !ok {
		return
	}
	g, err := s.Begin(r.Context(), v, h.Now(), h.Gone(v.World))
	switch {
	case errors.Is(err, ErrOff):
		reply(w, http.StatusOK, BeginResponse{Protection: ProtectionOff})
	case err != nil:
		h.fail(w, unit, err)
	default:
		reply(w, http.StatusOK, BeginResponse{Protection: ProtectionOn, Busy: g.Busy, Visit: g.Visit, Floor: g.Floor,
			TTLSeconds: int(LeaseTTL / time.Second)})
	}
}

func (h *Handler) End(w http.ResponseWriter, r *http.Request, unit string) {
	w.Header().Set(RouteHeader, "1")
	var in EndRequest
	if !read(w, r, &in) {
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	}
	v, s, ok := h.visit(w, unit, in.Chest)
	if !ok {
		return
	}
	switch err := s.End(r.Context(), v, h.Now(), h.Gone(v.World), in.Report); {
	case errors.Is(err, ErrFull):
		if _, said := h.full.LoadOrStore(unit, true); !said && h.Failed != nil {
			h.Failed(unit, err)
		}
	case err != nil && !errors.Is(err, ErrOff):
		h.fail(w, unit, err)
		return
	}
	reply(w, http.StatusOK, struct{}{})
}

func (h *Handler) Keep(w http.ResponseWriter, r *http.Request, unit string) {
	w.Header().Set(RouteHeader, "1")
	var in KeepRequest
	if !read(w, r, &in) {
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	}
	world, s, ok := h.known(w, unit)
	if !ok {
		return
	}
	switch err := s.Declare(r.Context(), world, unit, h.Now(), in.Keep); {
	case errors.Is(err, ErrOff):
		reply(w, http.StatusOK, BeginResponse{Protection: ProtectionOff})
	case err != nil:
		h.fail(w, unit, err)
	default:
		reply(w, http.StatusOK, BeginResponse{Protection: ProtectionOn})
	}
}
