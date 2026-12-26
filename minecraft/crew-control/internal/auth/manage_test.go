package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/pkg/xbox/xboxtest"
)

// member is one enrolled passkey and the browser signed in with it.
type member struct {
	c    *client
	k    *softKey
	name string
}

func seeded(t *testing.T, e *env, op, code string) member {
	t.Helper()
	// Apart in time, so the file lists them in the order they were made.
	e.clk.advance(time.Second)
	c, k := enrolled(t, e, op, code)
	return member{c, k, KeyOf(k.id)}
}

func (m member) invitesAnother(t *testing.T, op string) member {
	t.Helper()
	return seeded(t, m.c.e, op, makeInvite(t, m.c, op))
}

func (c *client) postFrom(from, path string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Crew-Request", "1")
	if from != "" {
		req.Header.Set("Origin", from)
	}
	for _, ck := range c.cookies {
		req.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
	}
	rec := httptest.NewRecorder()
	c.e.mux.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	return rec
}

func (c *client) askToRemove(target string, expect ...string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(map[string]any{"passkey": target, "expect": expect})
	return c.postFrom(origin, "/auth/passkeys/remove/options", raw)
}

func (m member) confirm(t *testing.T, options *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	return m.c.postFrom(origin, "/auth/passkeys/remove", m.k.get(answer{rpID: rpID, origin: origin, challenge: challengeOf(t, options)}, nil, 0))
}

func (m member) remove(t *testing.T, target string, expect ...string) *httptest.ResponseRecorder {
	t.Helper()
	rec := m.c.askToRemove(target, expect...)
	if rec.Code != http.StatusOK {
		return rec
	}
	return m.confirm(t, rec)
}

func (c *client) listing(t *testing.T) (out struct {
	Passkeys       []passkeyView
	Check, Blocked string
}) {
	t.Helper()
	rec := c.do(http.MethodGet, "/auth/passkeys", nil, false)
	mustOK(t, rec, "list")
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (c *client) entry(t *testing.T, name string) passkeyView {
	t.Helper()
	for _, p := range c.listing(t).Passkeys {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%s is not listed", name)
	return passkeyView{}
}

func sorted(names ...string) []string { slices.Sort(names); return names }

func held(t *testing.T, e *env) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.data, "passkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []Passkey
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, k := range list {
		out = append(out, KeyOf(k.ID))
	}
	return sorted(out...)
}

// editFile rewrites passkeys.json as an owner, or older code, would.
func editFile(t *testing.T, e *env, edit func([]map[string]any) []map[string]any) {
	t.Helper()
	path := filepath.Join(e.data, "passkeys.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(edit(list))
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func without(name string) func([]map[string]any) []map[string]any {
	return func(list []map[string]any) []map[string]any {
		return slices.DeleteFunc(list, func(k map[string]any) bool { return k["name"] == name })
	}
}

// theft is an owner, the passkey a thief enrolled from a session of theirs,
// and two more enrolled down that chain.
func theft(t *testing.T, e *env) (owner, thief, second, third member) {
	t.Helper()
	owner = seeded(t, e, "owner", "owner-code-0001")
	thief = owner.invitesAnother(t, "owner")
	second = thief.invitesAnother(t, "owner")
	third = second.invitesAnother(t, "josh")
	return owner, thief, second, third
}

func TestListShowsWhoInvitedWhom(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	l := owner.c.listing(t)
	if len(l.Passkeys) != 4 || l.Check != checkPasskey || l.Blocked != "" {
		t.Fatalf("%+v", l)
	}
	first := owner.c.entry(t, owner.name)
	if !first.Current || first.InvitedBy != nil || first.LastUsed != nil || !first.LeavesNone {
		t.Fatalf("first: %+v", first)
	}
	got := owner.c.entry(t, thief.name)
	if got.Current || got.InvitedBy.Name != owner.name || got.InvitedBy.Removed || got.LeavesNone ||
		!slices.Equal(got.Removes, sorted(thief.name, second.name, third.name)) {
		t.Fatalf("thief: %+v", got)
	}
	mustOK(t, thief.c.login(thief.k, thief.c.handle()), "login")
	if owner.c.entry(t, thief.name).LastUsed == nil {
		t.Fatal("a sign-in was not recorded")
	}
	rec := e.client().do(http.MethodGet, "/auth/passkeys", nil, false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d %s", rec.Code, rec.Body)
	}
	body := owner.c.do(http.MethodGet, "/auth/passkeys", nil, false).Body.String()
	if strings.Contains(body, "publicKey") || strings.Contains(body, "userHandle") || strings.Contains(body, b64.EncodeToString(owner.k.id)) {
		t.Fatalf("the list carries key material: %s", body)
	}
}

func TestRemovalTakesTheChainAndEndsIt(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	pending := makeInvite(t, third.c, "josh")
	kept := makeInvite(t, owner.c, "owner")
	log := e.logs()

	rec := owner.remove(t, thief.name, thief.name, second.name, third.name)
	mustOK(t, rec, "remove")
	if got := held(t, e); !slices.Equal(got, []string{owner.name}) {
		t.Fatalf("held: %v", got)
	}
	for i, m := range []member{thief, second, third} {
		if got := m.c.me(); got.Code != http.StatusUnauthorized {
			t.Errorf("removed %d is still signed in", i)
		}
		if got := m.c.login(m.k, owner.c.handle()); got.Code != http.StatusUnauthorized {
			t.Errorf("removed %d signed in again: %d", i, got.Code)
		}
	}
	if got := e.client().enrol(newSoftKey(t), "josh", pending); got.Code != http.StatusForbidden {
		t.Fatalf("an invite from a removed passkey: %d %s", got.Code, got.Body)
	}
	raw, _ := os.ReadFile(filepath.Join(e.data, "invites-issued.json"))
	if strings.Contains(string(raw), third.name) {
		t.Fatalf("its invite was not withdrawn: %s", raw)
	}
	mustOK(t, e.client().enrol(newSoftKey(t), "owner", kept), "the remover's own invite")
	mustOK(t, owner.c.me(), "the remover")

	l := log()
	for _, want := range []string{`"passkeys_removed"`, `"operator":"owner"`, `"count":3`, thief.name, second.name, third.name} {
		if !strings.Contains(l, want) {
			t.Errorf("log lacks %s:\n%s", want, l)
		}
	}
	lacks(t, l, b64.EncodeToString(thief.k.id), pending, kept)

	e.build(opJSON)
	if len(held(t, e)) != 2 || thief.c.me().Code != http.StatusUnauthorized {
		t.Fatal("a restart brought a removed passkey back")
	}
}

func TestRemovalFollowsALinkRemovedEarlier(t *testing.T) {
	for name, restart := range map[string]bool{"while running": false, "across a restart": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			owner, thief, second, third := theft(t, e)
			editFile(t, e, without(second.name))
			if restart {
				e.build(opJSON)
			}
			got := owner.c.entry(t, third.name)
			if !got.InvitedBy.Removed || got.InvitedBy.Operator != "owner" {
				t.Fatalf("third: %+v", got.InvitedBy)
			}
			mustOK(t, owner.remove(t, thief.name, thief.name, third.name), "remove")
			if got := held(t, e); !slices.Equal(got, []string{owner.name}) {
				t.Fatalf("held: %v", got)
			}
		})
	}
}

// Code from before inviters were recorded drops them when it rewrites the file.
func TestRemovalSurvivesARollbackThatDropsInviters(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	editFile(t, e, func(list []map[string]any) []map[string]any {
		for _, k := range list {
			delete(k, "name")
			delete(k, "invitedBy")
		}
		return list
	})
	e.build(opJSON)
	mustOK(t, owner.remove(t, thief.name, thief.name, second.name, third.name), "remove")
}

// Passkeys enrolled before the history existed are learnt from the file.
func TestHistoryIsLearntFromTheFile(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	if err := os.Remove(filepath.Join(e.data, "passkey-lineage.json")); err != nil {
		t.Fatal(err)
	}
	e.build(opJSON)
	editFile(t, e, without(second.name))
	mustOK(t, owner.remove(t, thief.name, thief.name, third.name), "remove")
}

func TestRemovalIsForTheListThatWasShown(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	rec := owner.c.askToRemove(thief.name, thief.name)
	refusedWith(t, http.StatusConflict, codeListChanged, rec.Code, rec.Body.String())

	asked := owner.c.askToRemove(thief.name, thief.name, second.name, third.name)
	mustOK(t, asked, "options")
	late := third.invitesAnother(t, "josh")
	rec = owner.confirm(t, asked)
	refusedWith(t, http.StatusConflict, codeListChanged, rec.Code, rec.Body.String())
	mustOK(t, late.c.me(), "nothing was removed")

	rec = owner.c.askToRemove("nobody", "nobody")
	refusedWith(t, http.StatusNotFound, codeUnknownPasskey, rec.Code, rec.Body.String())
}

func TestRemovalNeverLeavesNoPasskey(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	rec := owner.c.askToRemove(owner.name, owner.name)
	refusedWith(t, http.StatusConflict, codeLastPasskey, rec.Code, rec.Body.String())

	// A passkey of someone no longer an operator is not a way back in.
	josh := seeded(t, e, "josh", "josh-code-0002")
	e.build(`[{"id":"owner","name":"Owner"}]`)
	rec = owner.c.askToRemove(owner.name, owner.name)
	refusedWith(t, http.StatusConflict, codeLastPasskey, rec.Code, rec.Body.String())
	mustOK(t, owner.remove(t, josh.name, josh.name), "the unlisted one can go")
}

func TestRemovingYourOwnPasskeySignsYouOut(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	josh := seeded(t, e, "josh", "josh-code-0002")
	phone := owner.invitesAnother(t, "owner")
	rec := phone.remove(t, phone.name, phone.name)
	mustOK(t, rec, "remove own")
	if !strings.Contains(rec.Body.String(), `"signedOut":true`) || phone.c.cookies[SessionCookie] != nil {
		t.Fatalf("not signed out: %s", rec.Body)
	}
	mustOK(t, josh.c.me(), "others stay")
}

func TestRemovalNeedsThePasskeyItself(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	chain := []string{thief.name, second.name, third.name}
	cookie := owner.c.cookies[SessionCookie]

	for name, sign := range map[string]func(challenge string) []byte{
		"another passkey": func(ch string) []byte { return thief.k.get(answer{rpID: rpID, origin: origin, challenge: ch}, nil, 0) },
		"wrong origin": func(ch string) []byte {
			return owner.k.get(answer{rpID: rpID, origin: "https://evil.example", challenge: ch}, nil, 0)
		},
		"wrong challenge": func(string) []byte {
			return owner.k.get(answer{rpID: rpID, origin: origin, challenge: "bm9wZQ"}, nil, 0)
		},
		"nothing": func(string) []byte { return []byte(`{}`) },
	} {
		rec := owner.c.askToRemove(thief.name, chain...)
		mustOK(t, rec, name)
		rec = owner.c.postFrom(origin, "/auth/passkeys/remove", sign(challengeOf(t, rec)))
		refusedWith(t, http.StatusForbidden, "passkey_refused", rec.Code, rec.Body.String())
		e.clk.advance(removeRefill)
	}
	// The cookie alone, with no ceremony, asks for nothing.
	bare := &client{e: e, cookies: map[string]*http.Cookie{SessionCookie: cookie}}
	rec := bare.postFrom(origin, "/auth/passkeys/remove", []byte(`{}`))
	refusedWith(t, http.StatusBadRequest, "ceremony_expired", rec.Code, rec.Body.String())
	if len(held(t, e)) != 4 {
		t.Fatal("something was removed")
	}
}

func TestRemovalRequestsAreGuarded(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	body, _ := json.Marshal(map[string]any{"passkey": thief.name, "expect": []string{thief.name, second.name, third.name}})
	for _, path := range []string{"/auth/passkeys/remove/options", "/auth/passkeys/remove"} {
		for _, from := range []string{"", "null", "https://evil.example"} {
			if rec := owner.c.postFrom(from, path, body); rec.Code != http.StatusForbidden {
				t.Errorf("%s from %q: %d", path, from, rec.Code)
			}
		}
		if rec := owner.c.do(http.MethodPost, path, body, false); rec.Code != http.StatusForbidden {
			t.Errorf("%s without the header: %d", path, rec.Code)
		}
		rec := e.client().postFrom(origin, path, body)
		refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
	}
	for range removeBurst {
		mustOK(t, thief.c.askToRemove(second.name, second.name, third.name), "within the limit")
	}
	rec := thief.c.askToRemove(second.name, second.name, third.name)
	refusedWith(t, http.StatusTooManyRequests, "slow_down", rec.Code, rec.Body.String())
	mustOK(t, owner.c.askToRemove(second.name, second.name, third.name), "another passkey has its own limit")
}

func TestTwoRemovalsAtOnce(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	josh := seeded(t, e, "josh", "josh-code-0002")
	everyone := func(string) bool { return true }
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, q := range []removal{
		{target: josh.name, actor: owner.name, expect: []string{josh.name}, listed: everyone},
		{target: owner.name, actor: josh.name, expect: []string{owner.name}, listed: everyone},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = e.a.keys.Remove(q)
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), ErrActorGone) || len(held(t, e)) != 1 {
		t.Fatalf("%v, held %v", errs, held(t, e))
	}
}

// The invite is spent before the passkey is stored, and a removal can fall
// between the two.
func TestNothingIsStoredForAnInviterRemovedMeanwhile(t *testing.T) {
	e := newEnv(t)
	seeded(t, e, "owner", "owner-code-0001")
	k := newSoftKey(t)
	err := e.a.keys.Add(Passkey{ID: k.id, Operator: "josh", UserHandle: randomBytes(32), InvitedBy: "gone"})
	if !errors.Is(err, ErrInviterGone) || len(held(t, e)) != 1 {
		t.Fatalf("%v", err)
	}
}

func TestARemovedCredentialCannotComeBack(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	phone := owner.invitesAnother(t, "owner")
	mustOK(t, owner.remove(t, phone.name, phone.name), "remove")
	rec := e.client().enrol(phone.k, "owner", makeInvite(t, owner.c, "owner"))
	refusedWith(t, http.StatusBadRequest, "passkey_refused", rec.Code, rec.Body.String())
}

func TestAFailedWriteRemovesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	for _, failing := range []string{"history", "passkeys"} {
		t.Run(failing, func(t *testing.T) {
			e := newEnv(t)
			owner, thief, second, third := theft(t, e)
			if failing == "passkeys" {
				// The history stays writable, so only the second write fails.
				moved := filepath.Join(t.TempDir(), "passkey-lineage.json")
				raw, err := os.ReadFile(e.a.keys.lineagePath)
				if err == nil {
					err = os.WriteFile(moved, raw, 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
				e.a.keys.lineagePath = moved
			}
			if err := os.Chmod(e.data, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(e.data, 0o700) })
			// The passkey check cannot record its use either.
			rec := owner.remove(t, thief.name, thief.name, second.name, third.name)
			refusedWith(t, http.StatusInternalServerError, "internal", rec.Code, rec.Body.String())
			_, _, err := e.a.keys.Remove(removal{
				target: thief.name, actor: owner.name, expect: []string{thief.name, second.name, third.name},
				listed: e.a.listed,
			})
			if err == nil || len(held(t, e)) != 4 || len(owner.c.listing(t).Passkeys) != 4 {
				t.Fatalf("%v, held %v", err, held(t, e))
			}
			mustOK(t, third.c.me(), "not reported removed, so still signed in")
		})
	}
}

// The history can fail while the passkeys file would still take a write.
func TestAFailedHistoryWriteRemovesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	sealed := t.TempDir()
	raw, err := os.ReadFile(e.a.keys.lineagePath)
	if err == nil {
		err = os.WriteFile(filepath.Join(sealed, "passkey-lineage.json"), raw, 0o600)
	}
	if err == nil {
		err = os.Chmod(sealed, 0o500)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o700) })
	e.a.keys.lineagePath = filepath.Join(sealed, "passkey-lineage.json")

	rec := owner.remove(t, thief.name, thief.name, second.name, third.name)
	refusedWith(t, http.StatusInternalServerError, "internal", rec.Code, rec.Body.String())
	if len(held(t, e)) != 4 {
		t.Fatalf("held %v", held(t, e))
	}
}

func TestADamagedHistoryStopsRemovalAndNothingElse(t *testing.T) {
	for _, damage := range []string{"{", "null"} {
		t.Run(damage, func(t *testing.T) { damagedHistory(t, damage) })
	}
}

func damagedHistory(t *testing.T, damage string) {
	t.Helper()
	e := newEnv(t)
	owner, thief, _, _ := theft(t, e)
	path := filepath.Join(e.data, "passkey-lineage.json")
	if err := os.WriteFile(path, []byte(damage), 0o600); err != nil {
		t.Fatal(err)
	}
	e.build(opJSON)
	if l := owner.c.listing(t); l.Blocked != codeHistoryBroken || len(l.Passkeys) != 4 {
		t.Fatalf("%+v", l)
	}
	rec := owner.c.askToRemove(thief.name, thief.name)
	refusedWith(t, http.StatusConflict, codeHistoryBroken, rec.Code, rec.Body.String())
	mustOK(t, thief.c.login(thief.k, owner.c.handle()), "sign-in still works")
	owner.invitesAnother(t, "owner")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != damage {
		t.Fatalf("the damaged file was written over: %v %s", err, raw)
	}
}

func TestXbox_RemovalNeedsARecentSignIn(t *testing.T) {
	x := newXboxEnv(t, accounts)
	stolen := seeded(t, x.env, "owner", "owner-code-0001")
	other := stolen.invitesAnother(t, "owner")
	owner := x.client()
	x.signIn(owner, xboxtest.Account{XUID: ownerXUID, Gamertag: "O"})
	if l := owner.listing(t); l.Check != checkXbox || l.Blocked != "" {
		t.Fatalf("%+v", l)
	}
	// The stolen passkey is the owner's only one, so they need another left.
	josh := seeded(t, x.env, "josh", "josh-code-0002")

	x.clk.advance(issueFreshFor + 1)
	rec := owner.askToRemove(stolen.name, stolen.name, other.name)
	refusedWith(t, http.StatusForbidden, codeReauthRequired, rec.Code, rec.Body.String())

	x.signIn(owner, xboxtest.Account{XUID: ownerXUID, Gamertag: "O"})
	mustOK(t, owner.askToRemove(stolen.name, stolen.name, other.name), "options")
	rec = owner.postFrom(origin, "/auth/passkeys/remove", []byte(`{}`))
	mustOK(t, rec, "remove")
	if got := held(t, x.env); !slices.Equal(got, []string{josh.name}) || stolen.c.me().Code != http.StatusUnauthorized {
		t.Fatalf("held %v", got)
	}
}

// slowBody runs then just before the body's first byte is handed over, as a
// caller that sends slowly would let happen.
type slowBody struct {
	then func()
	rest io.Reader
}

func (s *slowBody) Read(p []byte) (int, error) {
	if s.then != nil {
		s.then()
		s.then = nil
	}
	return s.rest.Read(p)
}

// during posts body as c, running then while the server is still reading it.
func (c *client) during(h http.Handler, path string, body []byte, then func()) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, &slowBody{then: then, rest: bytes.NewReader(body)})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Crew-Request", "1")
	req.Header.Set("Origin", origin)
	for _, ck := range c.cookies {
		req.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRemovalRefusesRequestsAlreadyRunning(t *testing.T) {
	invite, _ := json.Marshal(map[string]string{"operator": "owner"})
	for name, path := range map[string]string{"a command": "/command", "an invite": "/auth/invites"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			owner, thief, second, third := theft(t, e)
			ran := false
			e.mux.Handle("POST /command", e.a.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran = true })))
			// The removal happens without the clock moving, so nothing refills.
			allowance := e.a.issueLimit["owner"].tokens
			rec := thief.c.during(e.mux, path, invite, func() {
				mustOK(t, owner.remove(t, thief.name, thief.name, second.name, third.name), "remove")
			})
			refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
			if ran {
				t.Fatal("the command ran")
			}
			if got := e.a.issueLimit["owner"].tokens; got != allowance {
				t.Fatalf("the removed request spent the allowance: %v, was %v", got, allowance)
			}
		})
	}
}

func TestASignOutStopsARemovalStillArriving(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	asked := owner.c.askToRemove(thief.name, thief.name, second.name, third.name)
	mustOK(t, asked, "options")
	proof := owner.k.get(answer{rpID: rpID, origin: origin, challenge: challengeOf(t, asked)}, nil, 0)
	// The same sign-in's cookie, signed out from another tab.
	tab := &client{e: e, cookies: maps.Clone(owner.c.cookies)}
	rec := owner.c.during(e.mux, "/auth/passkeys/remove", proof, func() {
		mustOK(t, tab.post("/auth/logout", map[string]string{}), "sign out")
	})
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
	if len(held(t, e)) != 4 {
		t.Fatal("something was removed")
	}
}

func TestASignOutBeforeTheWriteStopsTheRemoval(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	_, _, err := e.a.keys.Remove(removal{
		target: thief.name, actor: owner.name, expect: []string{thief.name, second.name, third.name},
		listed: e.a.listed, live: func() bool { return false },
	})
	if !errors.Is(err, ErrActorGone) || len(held(t, e)) != 4 {
		t.Fatalf("%v, held %v", err, held(t, e))
	}
}

func TestRemovalKeepsInvitesForPeopleItDidNotTouch(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	phone := owner.invitesAnother(t, "owner")
	waiting := makeInvite(t, owner.c, "josh")
	mustOK(t, owner.remove(t, phone.name, phone.name), "remove")
	mustOK(t, e.client().enrol(newSoftKey(t), "josh", waiting), "josh's invite")
}

// A passkey used without the person being verified is only a device in hand.
func TestRemovalRequiresUserVerification(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	asked := owner.c.askToRemove(thief.name, thief.name, second.name, third.name)
	mustOK(t, asked, "options")
	var options struct {
		PublicKey struct {
			UserVerification string `json:"userVerification"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(asked.Body.Bytes(), &options); err != nil || options.PublicKey.UserVerification != "required" {
		t.Fatalf("options: %v %s", err, asked.Body)
	}
	rec := owner.c.postFrom(origin, "/auth/passkeys/remove",
		owner.k.get(answer{rpID: rpID, origin: origin, challenge: challengeOf(t, asked), unverified: true}, nil, 0))
	refusedWith(t, http.StatusForbidden, "passkey_refused", rec.Code, rec.Body.String())
	if len(held(t, e)) != 4 {
		t.Fatal("something was removed")
	}
}

func TestASignOutStopsRemovalOptionsStillArriving(t *testing.T) {
	e := newEnv(t)
	owner, thief, second, third := theft(t, e)
	body, _ := json.Marshal(map[string]any{"passkey": thief.name, "expect": []string{thief.name, second.name, third.name}})
	tab := &client{e: e, cookies: maps.Clone(owner.c.cookies)}
	rec := owner.c.during(e.mux, "/auth/passkeys/remove/options", body, func() {
		mustOK(t, tab.post("/auth/logout", map[string]string{}), "sign out")
	})
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
}

func TestXbox_ARemovalCannotFinishAfterTheSignInGoesStale(t *testing.T) {
	x := newXboxEnv(t, accounts)
	first := seeded(t, x.env, "owner", "owner-code-0001")
	phone := first.invitesAnother(t, "owner")
	owner := x.client()
	x.signIn(owner, xboxtest.Account{XUID: ownerXUID, Gamertag: "O"})
	x.clk.advance(issueFreshFor - time.Minute)
	mustOK(t, owner.askToRemove(phone.name, phone.name), "options while fresh")
	x.clk.advance(2 * time.Minute)
	rec := owner.postFrom(origin, "/auth/passkeys/remove", []byte(`{}`))
	refusedWith(t, http.StatusForbidden, codeReauthRequired, rec.Code, rec.Body.String())
	if len(held(t, x.env)) != 2 {
		t.Fatal("something was removed")
	}
}

func TestRemovalDoesNotReviveAnOlderInvite(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	early := makeInvite(t, owner.c, "josh")
	josh := seeded(t, e, "josh", "josh-code-0002")
	mustOK(t, owner.remove(t, josh.name, josh.name), "remove")
	rec := e.client().enrol(newSoftKey(t), "josh", early)
	refusedWith(t, http.StatusForbidden, codeInviteRefused, rec.Code, rec.Body.String())
}

// A copy of the owner's sign-in can invite someone who has no passkey. Removing
// what the thief enrolled leaves that invite, and signing out ends it but not
// the copy. Removing the passkey the copy was made with ends the copy.
func TestSigningOutCancelsAnInviteMadeWithACopiedSession(t *testing.T) {
	e := newEnv(t)
	owner := seeded(t, e, "owner", "owner-code-0001")
	thief := &client{e: e, cookies: maps.Clone(owner.c.cookies)}
	planted := seeded(t, e, "owner", makeInvite(t, thief, "owner"))
	invite := makeInvite(t, thief, "josh")
	usable := func() int {
		return e.client().post("/auth/register/options", map[string]string{"operator": "josh", "invite": invite}).Code
	}

	mustOK(t, owner.c.login(owner.k, owner.c.handle()), "the owner's own sign-in")
	mustOK(t, owner.remove(t, planted.name, planted.name), "remove the thief's")
	if got := usable(); got != http.StatusOK {
		t.Fatalf("after the removal: %d; if it no longer stands, say so in the runbook", got)
	}
	mustOK(t, owner.c.post("/auth/logout", map[string]string{}), "sign out")
	if got := usable(); got != http.StatusForbidden {
		t.Fatalf("after signing out: %d", got)
	}
	if rec := thief.me(); rec.Code != http.StatusOK {
		t.Fatalf("the copy after a sign-out: %d; if it ends now, say so in the runbook", rec.Code)
	}

	e.invite("owner", "owner-code-0009")
	fresh := seeded(t, e, "owner", "owner-code-0009")
	mustOK(t, fresh.remove(t, owner.name, owner.name), "remove the old passkey")
	if rec := thief.me(); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the copy after the removal: %d %s", rec.Code, rec.Body)
	}
}
