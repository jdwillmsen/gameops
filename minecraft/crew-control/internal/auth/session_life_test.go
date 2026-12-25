package auth

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func signedIn(t *testing.T, e *env) *client {
	t.Helper()
	c := e.client()
	mustOK(t, c.enrol(newSoftKey(t), "owner", "owner-code-0001"), "enrol")
	return c
}

func TestSessionRenewsPastHalfLife(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	first := sessionOf(t, c)

	e.clk.advance(sessionTTL/2 - time.Hour)
	mustOK(t, c.me(), "me before half-life")
	if sessionOf(t, c) != first {
		t.Fatal("renewed before half its life was gone")
	}

	e.clk.advance(2 * time.Hour)
	mustOK(t, c.me(), "me after half-life")
	if sessionOf(t, c) == first {
		t.Fatal("not renewed past half-life")
	}
	// The renewed cookie carries the session a full lifetime again.
	e.clk.advance(sessionTTL - time.Hour)
	mustOK(t, c.me(), "inside the renewed lifetime")
}

func TestSessionNeverOutlivesItsMonth(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	step := sessionTTL/2 + time.Minute
	for elapsed := time.Duration(0); elapsed+step < sessionMax; elapsed += step {
		e.clk.advance(step)
		mustOK(t, c.me(), "kept alive")
	}
	e.clk.advance(sessionMax)
	if c.me().Code != http.StatusUnauthorized {
		t.Fatal("a continuously renewed session outlived the absolute limit")
	}
}

func TestLogoutEndsRenewedCopyAfterOldExpiry(t *testing.T) {
	e := newEnv(t)
	owner := signedIn(t, e)
	old := sessionOf(t, owner)
	e.clk.advance(sessionTTL/2 + time.Hour)
	copyC := e.client()
	copyC.cookies["__Host-crew_session"] = &http.Cookie{Name: "__Host-crew_session", Value: old}
	mustOK(t, copyC.me(), "copy renews")
	mustOK(t, owner.post("/auth/logout", map[string]string{}), "logout with the older cookie")
	step := sessionTTL/2 + time.Minute
	for i := 0; i < 20; i++ {
		e.clk.advance(step)
		if copyC.me().Code != http.StatusUnauthorized {
			t.Fatalf("renewed copy works again %v after sign-out", time.Duration(i+1)*step)
		}
	}
}

func TestIdleSessionLapses(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	e.clk.advance(sessionTTL + time.Minute)
	if c.me().Code != http.StatusUnauthorized {
		t.Fatal("idle session survived its lifetime")
	}
}

func TestLogoutEndsACopiedCookie(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	stolen := sessionOf(t, c)
	mustOK(t, c.post("/auth/logout", map[string]string{}), "logout")

	replay := func(e *env) int {
		cc := e.client()
		cc.cookies["__Host-crew_session"] = &http.Cookie{Name: "__Host-crew_session", Value: stolen}
		return cc.me().Code
	}
	if replay(e) != http.StatusUnauthorized {
		t.Fatal("a signed-out cookie still works")
	}
	// The sign-out is on disk, so a restart does not revive the cookie.
	e.build(opJSON)
	if replay(e) != http.StatusUnauthorized {
		t.Fatal("a signed-out cookie works again after restart")
	}
}

func TestLogoutEndsCookieBeforeRenewal(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	old := sessionOf(t, c)
	e.clk.advance(sessionTTL/2 + time.Hour)
	mustOK(t, c.me(), "renew")
	mustOK(t, c.post("/auth/logout", map[string]string{}), "logout")
	cc := e.client()
	cc.cookies["__Host-crew_session"] = &http.Cookie{Name: "__Host-crew_session", Value: old}
	if cc.me().Code != http.StatusUnauthorized {
		t.Fatal("the cookie from before a renewal survives sign-out")
	}
}

func TestMeReportsExpiry(t *testing.T) {
	e := newEnv(t)
	c := signedIn(t, e)
	rec := c.me()
	var got struct {
		Expires int64 `json:"expires"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Expires != e.clk.now().Add(sessionTTL).Unix() {
		t.Fatalf("expires = %d, err %v", got.Expires, err)
	}
}

func TestManySignOutsNeverReviveTheFirst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	path := filepath.Join(t.TempDir(), "signed-out.json")
	r := loadRevocations(path, func() time.Time { return now }, nil)
	for i := range 300 {
		r.add(fmt.Sprintf("sid-%d", i), now.Add(sessionMax).Unix()+int64(i))
	}
	if !r.has("sid-0") || !loadRevocations(path, r.now, nil).has("sid-0") {
		t.Fatal("the first sign-out was forgotten")
	}
	// Past their lifetime they are dropped at the next sign-out.
	now = now.Add(sessionMax + time.Hour)
	r.add("late", now.Add(sessionMax).Unix())
	if len(r.sids) != 1 {
		t.Fatalf("%d entries kept, want only the live one", len(r.sids))
	}
}

func TestASignedOutFileHoldingNullStillRecordsSignOuts(t *testing.T) {
	e := newEnv(t)
	owner, k := enrolled(t, e, "owner", "owner-code-0001")
	if err := os.WriteFile(filepath.Join(e.data, "signed-out.json"), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.build(opJSON)
	mustOK(t, owner.login(k, owner.handle()), "login")
	copied := &client{e: e, cookies: maps.Clone(owner.cookies)}
	mustOK(t, owner.post("/auth/logout", map[string]string{}), "sign out")
	for _, when := range []string{"now", "after a restart"} {
		if rec := copied.me(); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: a copied cookie still works: %d %s", when, rec.Code, rec.Body)
		}
		e.build(opJSON)
	}
}
