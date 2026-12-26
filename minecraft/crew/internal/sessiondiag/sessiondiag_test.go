package sessiondiag

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type writer struct{ n int }

func (w *writer) WritePacket(packet.Packet) error { w.n++; return nil }

func TestStatsFieldsDescribeTheSession(t *testing.T) {
	now := time.Unix(1000, 0)
	s := NewStats(func() time.Time { return now })
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(net.ErrClosed)

	f := s.Fields(ctx, net.ErrClosed)
	if f["ms_since_last_packet"] != int64(-1) || f["packets_read"] != 0 {
		t.Errorf("before any packet: %v", f)
	}

	w := &writer{}
	cw := s.Count(w)
	_ = cw.WritePacket(&packet.SubChunkRequest{})
	_ = cw.WritePacket(&packet.RequestChunkRadius{})
	s.PacketRead()
	s.PacketRead()
	now = now.Add(1500 * time.Millisecond)

	f = s.Fields(ctx, net.ErrClosed)
	want := map[string]any{"cause": net.ErrClosed.Error(), "disconnect_received": false, "ms_since_last_packet": int64(1500), "packets_read": 2, "sub_chunk_requests": 1}
	for k, v := range want {
		if f[k] != v {
			t.Errorf("%s = %v (%T), want %v", k, f[k], f[k], v)
		}
	}
	if w.n != 2 {
		t.Errorf("%d packets passed through, want 2", w.n)
	}
	for k := range f {
		switch k {
		case "x", "y", "z", "pos", "position", "coords", "coordinates", "dimension":
			t.Errorf("close log carries %q", k)
		}
	}
}

func TestStatsFieldsReportADisconnectAndItsReason(t *testing.T) {
	err := &net.OpError{Op: "read packet", Net: "minecraft", Err: minecraft.DisconnectError("Server closed")}
	f := NewStats(time.Now).Fields(context.Background(), err)
	if f["disconnect_received"] != true || f["disconnect_reason"] != "Server closed" {
		t.Errorf("fields = %v", f)
	}
}
