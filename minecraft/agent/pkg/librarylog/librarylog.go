// Package librarylog puts what the network libraries complain about into a
// client's log. Nothing it forwards may carry a world position, an address, a
// player's name or a token.
package librarylog

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxText      = 300
	maxInput     = 4096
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
	{regexp.MustCompile(`(https?://)[^/\s]+`), "${1}<addr>"},
	{regexp.MustCompile(`\blookup [^\s:]+`), "lookup <addr>"},
	{regexp.MustCompile(`\[[0-9a-fA-F.]*:[0-9a-fA-F:.]*(%[\w.\-]+)?\](:\d+)?`), "<addr>"},
	// Bare IPv6, which must not start inside a word: "host:19132:" is not one.
	{regexp.MustCompile(`(^|[^\w.\-])[0-9a-fA-F]{0,4}:[0-9a-fA-F]{0,4}:[0-9a-fA-F:.]*(%[\w.\-]+)?`), "${1}<addr>"},
	{regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?`), "<addr>"},
	{regexp.MustCompile(`\b[A-Za-z][\w\-]*(\.[\w\-]+)*:\d{2,5}\b`), "<addr>"},
	// Account ids.
	{regexp.MustCompile(`\b\d{15,}\b`), "<id>"},
	{regexp.MustCompile(`eyJ[\w\-.]+`), "<token>"},
	{regexp.MustCompile(`[A-Za-z0-9+/_=\-]{40,}`), "<redacted>"},
	{regexp.MustCompile(`[\[{(]\s*-?\d+(\.\d+)?([eE][+-]?\d+)?([ ,]+-?\d+(\.\d+)?([eE][+-]?\d+)?)+\s*[\]})]`), "<numbers>"},
	// Greedy: the value is free text, such as a line of chat, and may itself
	// hold " for ". The second rule takes one whose end was cut off.
	{regexp.MustCompile(`invalid value .* for `), "invalid value <redacted> for "},
	{regexp.MustCompile(`invalid value [^<].*$`), "invalid value <redacted>"},
}

// A quoted name or URL goes as a whole, to the end of the text when the cut
// took its closing quote, or left an escape half written.
var quoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*("|\\?$)`)

// NetherNet's channel names are fixed, and say which channel failed.
func redactQuoted(s string) string {
	switch s {
	case `"ReliableDataChannel"`, `"UnreliableDataChannel"`:
		return s
	}
	return `"<redacted>"`
}

// bound cuts an oversized text to what the rules may be run over. What a cut
// leaves half of no longer matches them, so the last word goes, and so does
// all of a value whose end can no longer be found.
func bound(s string) string {
	if len(s) <= maxInput {
		return s
	}
	s = clip(s, maxInput)
	s = s[:max(strings.LastIndexAny(s, " \n\t"), 0)]
	if i := strings.Index(s, "invalid value "); i >= 0 {
		s = s[:i] + "invalid value <redacted>"
	}
	return s
}

// clip cuts s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Redact makes library text safe and short enough to log.
func Redact(s string) string {
	// A decode error quotes the whole packet, and these rules are too slow to
	// run over that.
	s = strings.ReplaceAll(strings.TrimSpace(bound(s)), "\n", "; ")
	s = quoted.ReplaceAllStringFunc(s, redactQuoted)
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	if len(s) <= maxText {
		return s
	}
	return clip(s, maxText) + "..."
}

// Log receives the warnings and errors of one session's network libraries.
// The libraries log from their own goroutines.
type Log struct {
	sink func(level string, fields map[string]any)
	now  func() time.Time

	mu         sync.Mutex
	since      time.Time
	sent       int
	suppressed int
	// The newest record, cut short but not yet redacted.
	last, lastLevel, lastSource string
}

// New forwards each admitted record to sink with level "warn" or "error".
func New(sink func(level string, fields map[string]any), now func() time.Time) *Log {
	return &Log{sink: sink, now: now}
}

// Logger is what the dialer is given as its ErrorLog.
func (l *Log) Logger() *slog.Logger { return slog.New(handler{log: l, source: "library"}) }

// Last is the newest warning or error, kept even when the rate limit dropped
// its line: the one that closes a connection tends to follow a burst.
func (l *Log) Last() string {
	l.mu.Lock()
	last := l.last
	l.mu.Unlock()
	return Redact(last)
}

// Close writes one line for what the rate limit dropped and no later record
// has counted, with the newest of it: a session often ends inside the window.
func (l *Log) Close() {
	l.mu.Lock()
	n, level, source := l.suppressed, l.lastLevel, l.lastSource
	l.suppressed = 0
	l.mu.Unlock()
	if n == 0 {
		return
	}
	l.sink(level, map[string]any{"source": source, "message": "records suppressed", "error": l.Last(), "suppressed": n})
}

func (l *Log) record(level, source, message, errText string) {
	last := message
	if errText != "" {
		last += ": " + errText
	}

	l.mu.Lock()
	// Cut a little long, so that Redact still sees it was cut, and copied, so
	// that a huge error is not held by it.
	l.last, l.lastLevel, l.lastSource = strings.Clone(clip(last, maxInput+utf8.UTFMax)), level, source
	if now := l.now(); now.Sub(l.since) >= window {
		l.since, l.sent = now, 0
	}
	if l.sent >= maxPerWindow {
		l.suppressed++
		l.mu.Unlock()
		return
	}
	l.sent++
	suppressed := l.suppressed
	l.suppressed = 0
	l.mu.Unlock()

	fields := map[string]any{"source": source, "message": Redact(message)}
	if errText != "" {
		fields["error"] = Redact(errText)
	}
	if suppressed > 0 {
		fields["suppressed"] = suppressed
	}
	l.sink(level, fields)
}

// RakNet tags a logger so its records are told from the libraries above it,
// which bind the same attributes.
func RakNet(log *slog.Logger) *slog.Logger {
	if log == nil {
		return nil
	}
	return log.With("library", "raknet")
}

// handler drops every attribute but the error: the libraries attach whole
// signals, which hold session descriptions and identity tokens.
type handler struct {
	log     *Log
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

// with tells the libraries apart by what each binds to its logger.
func (h handler) with(a slog.Attr) handler {
	switch a.Key {
	case "library":
		h.source = a.Value.String()
	case "raddr":
		if h.source == "library" {
			h.source = "gophertunnel"
		}
	case "connection":
		h.source = "nethernet"
	case "error", "err":
		h.errText = a.Value.String()
	}
	return h
}
