package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/markers"
)

// ContainerSource reads one placed container out of the last snapshot.
type ContainerSource interface {
	Open(ctx context.Context, dim chunks.Dimension, x, y, z int32) (markers.Contents, error)
}

// maxContainerAsk is far past a dimension's name and three numbers.
const maxContainerAsk = 256

type containerAsk struct {
	Dimension string `json:"dimension"`
	X         *int32 `json:"x"`
	Y         *int32 `json:"y"`
	Z         *int32 `json:"z"`
}

// handleContainer serves what one chest, barrel or shulker box holds, to an
// admin. It changes nothing and is a POST so that where the container is
// travels in the body, which no access log along the way writes down.
func (s *Server) handleContainer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var ask containerAsk
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxContainerAsk))
	err := body.Decode(&ask)
	dimension, known := dimensionNamed(ask.Dimension)
	if err != nil || !known || ask.X == nil || ask.Y == nil || ask.Z == nil {
		http.Error(w, "a container is named by its dimension, x, y and z", http.StatusBadRequest)
		return
	}
	id, _ := auth.FromContext(r.Context())
	contents, err := s.Containers.Open(r.Context(), dimension, *ask.X, *ask.Y, *ask.Z)
	switch {
	case errors.Is(err, markers.ErrNoContainer):
		http.Error(w, "no container there", http.StatusNotFound)
	case errors.Is(err, markers.ErrUnreadable):
		s.log().Warn("map container not read", "xuid", id.XUID, "error_class", "unreadable")
		http.Error(w, "this container cannot be read", http.StatusUnprocessableEntity)
	case errors.Is(err, markers.ErrNoWorld), errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", "5")
		http.Error(w, "containers cannot be read just now", http.StatusServiceUnavailable)
	case err != nil:
		// The detail may name the record, and so the place, so it is left out.
		s.log().Warn("map container not read", "xuid", id.XUID, "error_class", "fault")
		http.Error(w, "this container cannot be read", http.StatusInternalServerError)
	default:
		// Who looked, and nothing of where or what was there.
		s.log().Info("map container opened", "xuid", id.XUID)
		writeJSON(w, http.StatusOK, contents)
	}
}
