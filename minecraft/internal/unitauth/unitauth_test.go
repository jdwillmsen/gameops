package unitauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var (
	labKey   = strings.Repeat("a", 64)
	oldKey   = strings.Repeat("b", 64)
	otherKey = strings.Repeat("c", 64)
)

func testAuth(onUse func(string, Kind)) *Auth {
	return New(Config{
		Shared: "shared-token",
		Keys:   map[string]Keys{"crew-lab": {Current: labKey, Previous: oldKey}, "other": {Current: otherKey}},
		Declared: func(id string) (string, string, bool) {
			return "crew-lab", "lab-alpha", id == "crew-01" || id == "crew-02"
		},
		OnUse: onUse,
	})
}

func ask(a *Auth, header string, extra ...string) (Caller, bool, int, string) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		r.Header.Set(extra[i], extra[i+1])
	}
	w := httptest.NewRecorder()
	c, ok := a.Authenticate(w, r)
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return c, ok, w.Code, body["reason_code"]
}

// The script that makes the units' tokens computes the same, so this value
// changes only with it.
func TestTokenVector(t *testing.T) {
	want := "crew1.crew-lab.crew-01.43d5e6509391aa58e582a8389e7f885737192d3b64ed402c95d7d9e1e96bbc7f"
	if got := Token(labKey, "crew-lab", "crew-01"); got != want {
		t.Fatalf("token = %q, want %q", got, want)
	}
}

func TestTrainerTokenVector(t *testing.T) {
	want := "crew1.crew-lab._trainer.dd39f9aff803294d192d115bc922038fb3171f8a0cb3834c876e720b463889a2"
	if got := Token(labKey, "crew-lab", Trainer); got != want {
		t.Fatalf("token = %q, want %q", got, want)
	}
}

// A world with a key missing must not accept a token made with no key at all.
func TestEmptyKeyAcceptsNothing(t *testing.T) {
	for name, keys := range map[string]Keys{
		"no current":  {Previous: oldKey},
		"no previous": {Current: labKey},
		"neither":     {},
	} {
		a := New(Config{Keys: map[string]Keys{"crew-lab": keys},
			Declared: func(string) (string, string, bool) { return "crew-lab", "", true }})
		if _, ok, _, _ := ask(a, "Bearer "+Token("", "crew-lab", "crew-01")); ok {
			t.Errorf("%s: a token made with an empty key was accepted", name)
		}
	}
}

func TestAuthenticate(t *testing.T) {
	a := testAuth(nil)
	good := Token(labKey, "crew-lab", "crew-01")
	for name, tc := range map[string]struct {
		header string
		ok     bool
		kind   Kind
		status int
		code   string
	}{
		"shared":                {"Bearer shared-token", true, KindShared, 200, ""},
		"unit":                  {"Bearer " + good, true, KindUnit, 200, ""},
		"previous key":          {"Bearer " + Token(oldKey, "crew-lab", "crew-01"), true, KindPrevious, 200, ""},
		"no header":             {"", false, "", 401, CodeRejected},
		"not bearer":            {good, false, "", 401, CodeRejected},
		"unknown key":           {"Bearer " + Token(strings.Repeat("d", 64), "crew-lab", "crew-01"), false, "", 401, CodeRejected},
		"another world's key":   {"Bearer " + Token(otherKey, "crew-lab", "crew-01"), false, "", 401, CodeRejected},
		"token of wrong world":  {"Bearer " + Token(otherKey, "other", "crew-01"), false, "", 403, CodeWorldMismatch},
		"unknown world":         {"Bearer " + Token(labKey, "nowhere", "crew-01"), false, "", 401, CodeRejected},
		"unit not declared":     {"Bearer " + Token(labKey, "crew-lab", "crew-09"), false, "", 401, CodeRejected},
		"renamed subject":       {"Bearer " + strings.Replace(good, ".crew-01.", ".crew-02.", 1), false, "", 401, CodeRejected},
		"truncated":             {"Bearer " + good[:len(good)-2], false, "", 401, CodeRejected},
		"extra part":            {"Bearer " + good + ".x", false, "", 401, CodeRejected},
		"key itself as a token": {"Bearer " + labKey, false, "", 401, CodeRejected},
	} {
		c, ok, status, code := ask(a, tc.header)
		if ok != tc.ok || c.Kind != tc.kind || status != tc.status || code != tc.code {
			t.Errorf("%s: got ok=%v kind=%q status=%d code=%q", name, ok, c.Kind, status, code)
		}
	}
	if _, ok, status, _ := ask(a, "Bearer "+good, "X-Forwarded-For", "203.0.113.1"); ok || status != http.StatusNotFound {
		t.Errorf("through the ingress: ok=%v status=%d", ok, status)
	}
}

func TestSharedTokenWithdrawn(t *testing.T) {
	a := New(Config{Keys: map[string]Keys{"crew-lab": {Current: labKey}},
		Declared: func(string) (string, string, bool) { return "crew-lab", "", true }})
	if !a.Enabled() {
		t.Fatal("keys alone must enable the routes")
	}
	for _, header := range []string{"Bearer ", "Bearer shared-token"} {
		if _, ok, _, _ := ask(a, header); ok {
			t.Errorf("%q accepted with no shared token", header)
		}
	}
	if New(Config{}).Enabled() {
		t.Fatal("nothing configured must leave the routes out")
	}
}

func TestOnUseReportsChangesOnly(t *testing.T) {
	var seen []string
	a := testAuth(func(unit string, k Kind) { seen = append(seen, unit+" "+string(k)) })
	for _, token := range []string{"shared-token", "shared-token", Token(labKey, "crew-lab", "crew-01"), Token(labKey, "crew-lab", "crew-01")} {
		c, _, _, _ := ask(a, "Bearer "+token)
		a.Speak(httptest.NewRecorder(), c, "crew-01")
	}
	// A refused attempt says nothing about the unit it named.
	c, _, _, _ := ask(a, "Bearer "+Token(labKey, "crew-lab", "crew-01"))
	a.Speak(httptest.NewRecorder(), c, "crew-02")
	if got, want := strings.Join(seen, "; "), "crew-01 shared; crew-01 unit"; got != want {
		t.Fatalf("seen = %q, want %q", got, want)
	}
}

func TestLoadKeys(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"crew-lab": labKey + "\n", "crew-lab.previous": oldKey, "short": "abc", "..data": "ignored",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := LoadKeys(dir)
	if err == nil || !strings.Contains(err.Error(), "short") || strings.Contains(err.Error(), "abc") {
		t.Errorf("err = %v, want one naming the short file and not its content", err)
	}
	if len(keys) != 1 || keys["crew-lab"] != (Keys{Current: labKey, Previous: oldKey}) {
		t.Errorf("loaded %d worlds", len(keys))
	}
}
