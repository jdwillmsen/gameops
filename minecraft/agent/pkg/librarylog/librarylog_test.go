package librarylog

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

func capture(now func() time.Time) (*Log, *[]line) {
	var lines []line
	l := New(func(level string, f map[string]any) { lines = append(lines, line{level, f}) }, now)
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

func TestRedactHidesExponentVectors(t *testing.T) {
	if got := Redact("bad pos [152.5 64 -4e-07]"); strings.Contains(got, "152.5") {
		t.Fatalf("position survived: %q", got)
	}
}

// Addresses and names are written apart so no scanner reads them as real.
func TestRedactRemovesAddressesNamesAndAccountIDs(t *testing.T) {
	v4 := strings.Join([]string{"192", "0", "2", "7"}, ".")
	for _, tc := range []struct{ in, secret string }{
		{"read udp " + v4 + ":50000->" + v4 + ":19132: i/o timeout", v4},
		{"dial udp [2001:db8::17]:19132: network is unreachable", "db8"},
		{"candidate 2001:db8:0:0:0:0:0:17 failed", "db8"},
		{"connect to fe80::1%eth0 failed", "fe80"},
		{"dial udp: lookup bedrock.example.test on " + v4 + ":53: no such host", "bedrock"},
		{"dial tcp bedrock.example.test:19132: refused", "bedrock"},
		{"dial tcp minecraft-lab:19132: refused", "minecraft-lab"},
		{"GET http://minecraft-lab/v1/join: 403", "minecraft-lab"},
		{`unknown player "Some Name" in list`, "Some Name"},
		{"duplicate login for 2535400000000000", "2535400000000000"},
	} {
		if got := Redact(tc.in); strings.Contains(got, tc.secret) {
			t.Errorf("Redact(%q) = %q, still carries %q", tc.in, got, tc.secret)
		}
	}
}

func TestRakNetRecordsKeepTheirOwnSource(t *testing.T) {
	l, lines := capture(time.Now)
	// The library binds the same attributes as the one above it once dialled.
	RakNet(l.Logger()).With("src", "dialer", "raddr", "x").Error("handle packet: boom")
	if got := (*lines)[0].fields["source"]; got != "raknet" {
		t.Errorf("source = %v", got)
	}
	if RakNet(nil) != nil {
		t.Error("no logger became one")
	}
}

// Each input is one only the rule it is named for catches.
func TestRedactPerRule(t *testing.T) {
	filler := strings.Repeat("q", 45)
	for name, tc := range map[string]struct{ in, want string }{
		"user in a non-web URL": {"dial turn://someone:pw@relay failed", "dial turn://<redacted>@relay failed"},
		"bracketed IPv6":        {"dial [2001:db8::17]:19132 failed", "dial <addr> failed"},
		"a long blob":           {"bad key " + filler, "bad key <redacted>"},
		"an IPv6 zone":          {"connect to fe80::1%br-1a2b3c failed", "connect to <addr> failed"},
		"chat holding for":      {"invalid value 'come to the base for dinner Alice' for message: too long", "invalid value <redacted> for message: too long"},
		"a value cut off":       {"invalid value 'come to the base", "invalid value <redacted>"},
		"a quote cut off":       {`unknown player "Some Na`, `unknown player "<redacted>"`},
		"a channel name":        {`data channel "UnreliableDataChannel" closed by remote peer`, `data channel "UnreliableDataChannel" closed by remote peer`},
		"a channel unquoted":    {"create ReliableDataChannel: refused", "create ReliableDataChannel: refused"},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", name, tc.in, got, tc.want)
		}
	}
}

func TestRedactLooksAtOnlyTheStartOfAHugeError(t *testing.T) {
	// Short once redacted, so only the cut on the input can drop the tail, and
	// the word the cut fell in goes with it.
	in := "left 0x" + strings.Repeat("0", maxInput) + " tail"
	if got := Redact(in); got != "left" {
		t.Errorf("Redact = %q", got)
	}
	l, _ := capture(time.Now)
	l.Logger().Error(strings.Repeat("ab ", 1<<20))
	if len(l.last) > maxInput+utf8.UTFMax {
		t.Errorf("%d bytes kept of a huge error", len(l.last))
	}
}

func TestCloseReportsWhatWasSuppressedOnce(t *testing.T) {
	l, lines := capture(time.Now)
	l.Close()
	if len(*lines) != 0 {
		t.Fatalf("closing a quiet log wrote %v", *lines)
	}
	for range maxPerWindow {
		l.Logger().Warn("noise")
	}
	l.Logger().Warn("more noise")
	l.Logger().Error("it closed", "error", errors.New("boom"))
	l.Close()
	l.Close()
	if len(*lines) != maxPerWindow+1 {
		t.Fatalf("%d lines, want one more than the cap", len(*lines))
	}
	got := (*lines)[maxPerWindow]
	if got.level != "error" || got.fields["suppressed"] != 2 || got.fields["error"] != "it closed: boom" {
		t.Errorf("closing line = %+v", got)
	}
}

// Each of these is cut where what is left no longer matches its rule. Hex
// collapses, which brings the cut within what is logged.
func TestRedactLeaksNothingAtTheCut(t *testing.T) {
	// at pads head so that the cut falls straight after kept.
	at := func(kept, rest string) string {
		return "x 0x" + strings.Repeat("0", maxInput-len("x 0x ")-len(kept)) + " " + kept + rest
	}
	v4 := strings.Join([]string{"192", "0", "2"}, ".")
	chat := "invalid value 'meet for lunch Alice " + strings.Repeat("la ", maxInput) + "' for message: too long"
	for name, tc := range map[string]struct{ in, want string }{
		"a value holding for":    {"read: " + chat, "read: invalid value <redacted>"},
		"a cut after backslash":  {`unknown player "Some Na\`, `unknown player "<redacted>"`},
		"a cut through address":  {at(v4, ".7 end"), "x <hex>"},
		"a cut through an id":    {at("25354000000000", "00 end"), "x <hex>"},
		"an unbroken huge value": {strings.Repeat("A", 2*maxInput), ""},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
		// Last works from its own shorter copy, which must redact the same.
		l, _ := capture(time.Now)
		l.Logger().Error(tc.in)
		if got := l.Last(); got != tc.want {
			t.Errorf("%s: Last() = %q, want %q", name, got, tc.want)
		}
	}
}

func TestLastIsRedacted(t *testing.T) {
	l, _ := capture(time.Now)
	l.Logger().Error("dial udp " + strings.Join([]string{"192", "0", "2", "7"}, ".") + ":19132 failed")
	if got := l.Last(); got != "dial udp <addr> failed" {
		t.Errorf("Last() = %q", got)
	}
}
