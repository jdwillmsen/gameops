package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func testTool(name string, out string, err error) Tool {
	return Tool{
		Name:        name,
		Description: "test tool",
		Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
		Invoke: func(context.Context, json.RawMessage, string) (string, error) {
			return out, err
		},
	}
}

func TestDefinitionsAreWireShaped(t *testing.T) {
	r := NewRegistry(testTool("players_online", "two players", nil))
	defs := r.Definitions()
	if len(defs) != 1 {
		t.Fatalf("Definitions len = %d, want 1", len(defs))
	}
	encoded, err := json.Marshal(defs[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"type":"function"`, `"name":"players_online"`, `"parameters"`} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("definition JSON %s missing %s", encoded, want)
		}
	}
}

func TestInvokeUnknownTool(t *testing.T) {
	r := NewRegistry(testTool("known", "ok", nil))
	if _, err := r.Invoke(context.Background(), "nope", nil, "xuid"); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("Invoke unknown err = %v, want ErrUnknownTool", err)
	}
}

func TestInvokePassesCallerAndTruncates(t *testing.T) {
	var gotCaller string
	r := NewRegistry(Tool{
		Name:   "echo_caller",
		Schema: json.RawMessage(`{"type":"object","properties":{}}`),
		Invoke: func(_ context.Context, _ json.RawMessage, caller string) (string, error) {
			gotCaller = caller
			return strings.Repeat("x", MaxToolResultChars+50), nil
		},
	})
	out, err := r.Invoke(context.Background(), "echo_caller", nil, "2535400000000002")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if gotCaller != "2535400000000002" {
		t.Errorf("caller = %q, want the XUID the loop injected", gotCaller)
	}
	if len(out) != MaxToolResultChars {
		t.Errorf("result len = %d, want it truncated to %d", len(out), MaxToolResultChars)
	}
}

func TestInvokeTruncatesOnRuneBoundary(t *testing.T) {
	// Place a two-byte rune ("é") straddling the cap so a byte-index slice
	// lands on its second byte: prefix fills bytes 0-398, the rune's first
	// byte sits at 399, its second byte at 400 -- exactly where the old
	// out[:400] slice cut.
	prefix := strings.Repeat("x", MaxToolResultChars-1)
	out := prefix + "é" + strings.Repeat("y", 50)
	r := NewRegistry(testTool("multibyte", out, nil))
	got, err := r.Invoke(context.Background(), "multibyte", nil, "xuid")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("result is not valid UTF-8: %q", got)
	}
	if len(got) > MaxToolResultChars {
		t.Errorf("result len = %d, want <= %d", len(got), MaxToolResultChars)
	}
}

func TestRegistrySkipsMalformedTools(t *testing.T) {
	r := NewRegistry(
		testTool("", "unnamed", nil),
		Tool{Name: "no_invoke", Schema: json.RawMessage(`{}`)},
		testTool("good", "ok", nil),
	)
	if r.Len() != 1 {
		t.Fatalf("Len = %d, want 1 -- unnamed and nil-Invoke tools must be dropped", r.Len())
	}
}

func TestRegistryHas(t *testing.T) {
	r := NewRegistry(
		testTool("players_online", "two players", nil),
		testTool("", "unnamed", nil),
		testTool("   ", "blank", nil),
		Tool{Name: "no_invoke", Schema: json.RawMessage(`{}`)},
	)
	cases := []struct {
		name string
		want bool
	}{
		{"players_online", true},
		{"  players_online\t\n", true},
		{"unknown", false},
		{"", false},
		{"   ", false},
		{"no_invoke", false},
	}
	for _, tc := range cases {
		if got := r.Has(tc.name); got != tc.want {
			t.Errorf("Has(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRegistryHasNilReceiver(t *testing.T) {
	var r *Registry
	if r.Has("players_online") {
		t.Error("nil Registry.Has returned true for a tool name")
	}
	if r.Has("") {
		t.Error("nil Registry.Has returned true for an empty name")
	}
}

func TestInvokeHonoursAPerToolCap(t *testing.T) {
	long := strings.Repeat("a", 2000)
	r := NewRegistry(
		Tool{Name: "default", Invoke: func(context.Context, json.RawMessage, string) (string, error) { return long, nil }},
		Tool{Name: "wide", MaxResultChars: 1200, Invoke: func(context.Context, json.RawMessage, string) (string, error) { return long, nil }},
	)
	for name, want := range map[string]int{"default": MaxToolResultChars, "wide": 1200} {
		out, err := r.Invoke(t.Context(), name, nil, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := len([]rune(out)); got > want {
			t.Errorf("%s returned %d runes, want at most %d", name, got, want)
		}
		if got := len([]rune(out)); got < want-5 {
			t.Errorf("%s returned %d runes, want close to %d: the cap should cut, not shrink", name, got, want)
		}
	}
}
