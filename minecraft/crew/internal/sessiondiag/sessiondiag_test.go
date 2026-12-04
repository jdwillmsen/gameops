package sessiondiag

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestRedactRemovesPositionsAndSecrets(t *testing.T) {
	// Assembled so secret scanners do not read the fixture as a live token.
	jwt := "eyJ" + strings.Repeat("a", 20) + "." + strings.Repeat("b", 20) + ".sig"
	filler := strings.Repeat("z", 8)
	for _, tc := range []struct{ in, secret string }{
		{"decode packet *packet.MovePlayer: 4 unread bytes left: 0x0000c842", "0000c842"},
		{"verify server identity token: " + jwt, "eyJ"},
		{"bad pose [152.5 64 -401.25]", "-401"},
		{"bad block {12 64 -400}", "-400"},
		{"invalid value 1234.5 for Position: out of range", "1234.5"},
		{"offer a=ice-pwd:" + filler + " end", filler},
		{"Authorization: Bearer " + filler + ".def", filler},
		{"GET http://user:" + filler + "@host:1/v1/join?sig=deadbeef: 403", filler},
		{"GET http://host:1/v1/join?sig=deadbeef: 403", "deadbeef"},
	} {
		if got := Redact(tc.in); strings.Contains(got, tc.secret) {
			t.Errorf("Redact(%q) = %q, still carries %q", tc.in, got, tc.secret)
		}
	}
}

func TestRedactKeepsTheDiagnosisAndBoundsIt(t *testing.T) {
	in := "read batch: decompress batch: unknown compression algorithm 7"
	if got := Redact(in); got != in {
		t.Errorf("Redact(%q) = %q, want it unchanged", in, got)
	}
	if got := Redact("a\nb"); got != "a; b" {
		t.Errorf("newline: %q, want one line", got)
	}
	if got := Redact(strings.Repeat("ab ", 1000)); len(got) > maxText+3 {
		t.Errorf("len = %d, want at most %d", len(got), maxText+3)
	}
}

type line struct {
	level  string
	fields map[string]any
}

func capture(now func() time.Time) (*LibraryLog, *[]line) {
	var lines []line
	l := NewLibraryLog(func(level string, f map[string]any) { lines = append(lines, line{level, f}) }, now)
	return l, &lines
}

func TestLibraryLogForwardsWarningsAndErrorsWithOnlyTheErrorAttr(t *testing.T) {
	l, lines := capture(time.Now)
	log := l.Logger()
	log.Debug("noise")
	log.Info("noise")
	log.With("raddr", "10.0.0.1:19132").Error("read batch: boom")
	log.With(slog.Group("connection", slog.Uint64("id", 1))).Warn("dropping signal", "signal", "SECRETSDP", "error", errors.New("full"))

	if len(*lines) != 2 {
		t.Fatalf("%d lines, want 2: %v", len(*lines), *lines)
	}
	first, second := (*lines)[0], (*lines)[1]
	if first.level != "error" || first.fields["message"] != "read batch: boom" || first.fields["source"] != "gophertunnel" {
		t.Errorf("first = %+v", first)
	}
	if second.level != "warn" || second.fields["error"] != "full" || second.fields["source"] != "nethernet" {
		t.Errorf("second = %+v", second)
	}
	if s := fmt.Sprint(second.fields); strings.Contains(s, "SECRETSDP") {
		t.Errorf("fields = %s, want other attributes dropped", s)
	}
	if got := l.Last(); got != "dropping signal: full" {
		t.Errorf("Last() = %q", got)
	}
}

func TestLibraryLogIsRateLimitedButRemembersTheLastError(t *testing.T) {
	now := time.Unix(1000, 0)
	l, lines := capture(func() time.Time { return now })
	for i := range maxPerWindow + 50 {
		l.Logger().Error(fmt.Sprintf("failure %d", i))
	}
	if len(*lines) != maxPerWindow {
		t.Fatalf("%d lines, want %d", len(*lines), maxPerWindow)
	}
	if want := fmt.Sprintf("failure %d", maxPerWindow+49); l.Last() != want {
		t.Errorf("Last() = %q, want %q", l.Last(), want)
	}
	now = now.Add(window)
	l.Logger().Error("later")
	if got := (*lines)[len(*lines)-1].fields["suppressed"]; got != 50 {
		t.Errorf("suppressed = %v, want 50", got)
	}
}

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

func TestRedactHidesExponentVectors(t *testing.T) {
	if got := Redact("bad pos [152.5 64 -4e-07]"); strings.Contains(got, "152.5") {
		t.Fatalf("position survived: %q", got)
	}
}
