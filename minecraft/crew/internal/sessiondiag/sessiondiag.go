// Package sessiondiag makes a dropped session explain itself in the unit's
// log: what the network libraries complained about, and how far the session
// had got. Nothing here may carry a world position or a token.
package sessiondiag

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	maxText      = 300
	maxPerWindow = 20
	window       = time.Minute
)

// Library errors quote what they failed on: a decode error dumps the unread
// payload, which can hold a position, and signaling errors can quote tokens.
var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`0x[0-9a-fA-F]+`), "<hex>"},
	{regexp.MustCompile(`a=(identity|ice-pwd|ice-ufrag|fingerprint|candidate):.*?( |$)`), "a=$1:<redacted>$2"},
	{regexp.MustCompile(`(?i)bearer \S+`), "Bearer <redacted>"},
	{regexp.MustCompile(`//[^/\s@]+@`), "//<redacted>@"},
	{regexp.MustCompile(`\?[^\s":]+`), "?<redacted>"},
	{regexp.MustCompile(`eyJ[\w\-.]+`), "<token>"},
	{regexp.MustCompile(`[A-Za-z0-9+/_=\-]{40,}`), "<redacted>"},
	{regexp.MustCompile(`[\[{(]\s*-?\d+(\.\d+)?([eE][+-]?\d+)?([ ,]+-?\d+(\.\d+)?([eE][+-]?\d+)?)+\s*[\]})]`), "<numbers>"},
	{regexp.MustCompile(`invalid value .*? for `), "invalid value <redacted> for "},
}

// Redact makes library text safe and short enough to log.
func Redact(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", "; ")
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	if len(s) <= maxText {
		return s
	}
	cut := maxText
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// LibraryLog receives the warnings and errors of one session's network
// libraries. The libraries log from their own goroutines.
type LibraryLog struct {
	sink func(level string, fields map[string]any)
	now  func() time.Time

	mu         sync.Mutex
	since      time.Time
	sent       int
	suppressed int
	last       string
}

// NewLibraryLog forwards each admitted record to sink with level "warn" or
// "error".
func NewLibraryLog(sink func(level string, fields map[string]any), now func() time.Time) *LibraryLog {
	return &LibraryLog{sink: sink, now: now}
}

// Logger is what the dialer is given as its ErrorLog.
func (l *LibraryLog) Logger() *slog.Logger { return slog.New(handler{log: l, source: "library"}) }

// Last is the newest warning or error, kept even when the rate limit dropped
// its line: the one that closes a connection tends to follow a burst.
func (l *LibraryLog) Last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

func (l *LibraryLog) record(level, source, message, errText string) {
	fields := map[string]any{"source": source, "message": Redact(message)}
	last := message
	if errText != "" {
		fields["error"] = Redact(errText)
		last += ": " + errText
	}

	l.mu.Lock()
	l.last = Redact(last)
	if now := l.now(); now.Sub(l.since) >= window {
		l.since, l.sent = now, 0
	}
	if l.sent >= maxPerWindow {
		l.suppressed++
		l.mu.Unlock()
		return
	}
	l.sent++
	if l.suppressed > 0 {
		fields["suppressed"] = l.suppressed
		l.suppressed = 0
	}
	l.mu.Unlock()
	l.sink(level, fields)
}

// handler drops every attribute but the error: the libraries attach whole
// signals, which hold session descriptions and identity tokens.
type handler struct {
	log     *LibraryLog
	source  string
	errText string
}

func (h handler) Enabled(_ context.Context, level slog.Level) bool { return level >= slog.LevelWarn }

func (h handler) Handle(_ context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		h = h.with(a)
		return true
	})
	level := "warn"
	if r.Level >= slog.LevelError {
		level = "error"
	}
	h.log.record(level, h.source, r.Message, h.errText)
	return nil
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for _, a := range attrs {
		h = h.with(a)
	}
	return h
}

func (h handler) WithGroup(string) slog.Handler { return h }

// with tells the two libraries apart by what each binds to its logger.
func (h handler) with(a slog.Attr) handler {
	switch a.Key {
	case "raddr":
		h.source = "gophertunnel"
	case "connection":
		h.source = "nethernet"
	case "error", "err":
		h.errText = a.Value.String()
	}
	return h
}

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
		f["cause"] = Redact(cause.Error())
	}
	var reason minecraft.DisconnectError
	if errors.As(readErr, &reason) || errors.As(cause, &reason) {
		f["disconnect_received"] = true
		f["disconnect_reason"] = Redact(string(reason))
	}
	return f
}
