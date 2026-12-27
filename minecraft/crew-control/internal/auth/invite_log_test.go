package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The log says which of the two it was, at both places an invite is turned
// down, and never carries a code or a code's hash.
func TestRefusedInviteLogsItsReason(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = log
	defer func() { os.Stdout = stdout }()

	const spent, replaced, guess = "owner-code-0001", "owner-code-0003", "owner-code-9999"
	e := newEnv(t)
	options := func(c *client, code string) []byte {
		rec := c.post("/auth/register/options", map[string]string{"operator": "owner", "invite": code})
		return rec.Body.Bytes()
	}
	finish := func(c *client, opts []byte) {
		var o struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		}
		if err := json.Unmarshal(opts, &o); err != nil || o.PublicKey.Challenge == "" {
			t.Fatalf("options: %s", opts)
		}
		c.finish("/auth/register/finish", newSoftKey(t).create(answer{rpID: rpID, origin: origin, challenge: o.PublicKey.Challenge}))
	}

	winner, loser := e.client(), e.client()
	won, lost := options(winner, spent), options(loser, spent)
	finish(winner, won)
	finish(loser, lost)        // used, at finish
	options(e.client(), spent) // used, at options
	options(e.client(), guess) // wrong, at options

	e.invite("owner", replaced)
	c := e.client()
	open := options(c, replaced)
	e.invite("owner", "owner-code-0004")
	finish(c, open) // wrong, at finish

	out, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for line := range strings.Lines(string(out)) {
		var ev struct {
			Event  string `json:"event"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Event == "invite_refused" {
			reasons = append(reasons, ev.Reason)
		}
	}
	if want := []string{"used", "used", "wrong", "wrong"}; !slices.Equal(reasons, want) {
		t.Errorf("reasons %q, want %q", reasons, want)
	}
	for _, code := range []string{spent, replaced, guess, "owner-code-0004"} {
		for _, secret := range []string{code, codeHash(code), codeHash(code)[:12]} {
			if strings.Contains(string(out), secret) {
				t.Errorf("the log carries a code or its hash: %s", out)
			}
		}
	}
}
