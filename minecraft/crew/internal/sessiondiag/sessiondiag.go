// Package sessiondiag describes how far a dropped session had got, for the
// unit's log. Nothing here may carry a world position or a token.
package sessiondiag

import (
	"context"
	"errors"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/librarylog"
)

// PacketWriter is the part of a connection Stats counts on.
type PacketWriter interface{ WritePacket(packet.Packet) error }

// Stats counts what a session did. Only the session's read loop uses it.
type Stats struct {
	now       func() time.Time
	lastRead  time.Time
	read      int
	subChunks int
}

func NewStats(now func() time.Time) *Stats { return &Stats{now: now} }

func (s *Stats) PacketRead() {
	s.read++
	s.lastRead = s.now()
}

// Count passes packets on to w, counting the sub-chunk requests.
func (s *Stats) Count(w PacketWriter) PacketWriter { return counter{s, w} }

type counter struct {
	stats *Stats
	w     PacketWriter
}

func (c counter) WritePacket(pk packet.Packet) error {
	if _, ok := pk.(*packet.SubChunkRequest); ok {
		c.stats.subChunks++
	}
	return c.w.WritePacket(pk)
}

// Fields describes a session that ended with readErr on the connection whose
// context is conn.
func (s *Stats) Fields(conn context.Context, readErr error) map[string]any {
	since := int64(-1)
	if !s.lastRead.IsZero() {
		since = s.now().Sub(s.lastRead).Milliseconds()
	}
	f := map[string]any{
		"disconnect_received":  false,
		"ms_since_last_packet": since,
		"packets_read":         s.read,
		"sub_chunk_requests":   s.subChunks,
	}
	cause := context.Cause(conn)
	if cause != nil {
		f["cause"] = librarylog.Redact(cause.Error())
	}
	var reason minecraft.DisconnectError
	if errors.As(readErr, &reason) || errors.As(cause, &reason) {
		f["disconnect_received"] = true
		f["disconnect_reason"] = librarylog.Redact(string(reason))
	}
	return f
}
