package auth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/pkg/xbox/xboxtest"
)

func enrolled(t *testing.T, e *env, op, code string) (*client, *softKey) {
	t.Helper()
	c, k := e.client(), newSoftKey(t)
	mustOK(t, c.enrol(k, op, code), "enrol "+op)
	return c, k
}

func makeInvite(t *testing.T, c *client, op string) string {
	t.Helper()
	rec := c.post("/auth/invites", map[string]string{"operator": op})
	mustOK(t, rec, "invite "+op)
	var out struct{ Operator, Invite string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Operator != op || len(out.Invite) < 32 {
		t.Fatalf("invite reply: %s", rec.Body)
	}
	return out.Invite
}

func refusedWith(t *testing.T, code int, want string, got int, body string) {
	t.Helper()
	if got != code || !strings.Contains(body, want) {
		t.Fatalf("got %d %s, want %d %s", got, body, code, want)
	}
}

func TestIssuedInviteEnrolsAnotherDeviceOnce(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	code := makeInvite(t, c, "owner")

	stored, err := os.ReadFile(filepath.Join(e.data, "invites-issued.json"))
	if err != nil || strings.Contains(string(stored), code) {
		t.Fatalf("only the digest may be stored: %v %s", err, stored)
	}
	mustOK(t, e.client().enrol(newSoftKey(t), "owner", code), "second device")
	rec := e.client().enrol(newSoftKey(t), "owner", code)
	refusedWith(t, http.StatusForbidden, codeInviteUsed, rec.Code, rec.Body.String())
}

func TestIssuedInviteSurvivesARestartAndExpires(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	code := makeInvite(t, c, "josh")
	e.build(opJSON)
	mustOK(t, e.client().post("/auth/register/options", map[string]string{"operator": "josh", "invite": code}), "after restart")
	e.clk.advance(issuedTTL)
	rec := e.client().enrol(newSoftKey(t), "josh", code)
	refusedWith(t, http.StatusForbidden, codeInviteRefused, rec.Code, rec.Body.String())
}

func TestIssuedInviteIsOnlyForItsOperatorAndOnlyTheLatest(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	first := makeInvite(t, c, "owner")
	second := makeInvite(t, c, "owner")
	for name, req := range map[string][2]string{"replaced": {"owner", first}, "other operator": {"josh", second}} {
		rec := e.client().enrol(newSoftKey(t), req[0], req[1])
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestNobodyIsInvitedIntoAnAccountAlreadyInUse(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	early := makeInvite(t, c, "josh")
	enrolled(t, e, "josh", "josh-code-0002")

	rec := c.post("/auth/invites", map[string]string{"operator": "josh"})
	refusedWith(t, http.StatusForbidden, codeInviteForbidden, rec.Code, rec.Body.String())
	rec = e.client().enrol(newSoftKey(t), "josh", early)
	refusedWith(t, http.StatusForbidden, codeInviteRefused, rec.Code, rec.Body.String())
	list := c.do(http.MethodGet, "/auth/invites", nil, false)
	if got := strings.TrimSpace(list.Body.String()); got != `{"blocked":"","operators":[{"id":"owner","name":"Owner"}]}` {
		t.Fatalf("targets: %s", got)
	}
}

func TestRemovingThePasskeyWithdrawsItsInvites(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	code := makeInvite(t, c, "owner")
	if err := os.WriteFile(filepath.Join(e.data, "passkeys.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := e.client().enrol(newSoftKey(t), "owner", code)
	refusedWith(t, http.StatusForbidden, codeInviteRefused, rec.Code, rec.Body.String())
}

func TestInvitesNeedAFreshSignedInPost(t *testing.T) {
	e := newEnv(t)
	body := map[string]string{"operator": "owner"}
	rec := e.client().post("/auth/invites", body)
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())

	c, k := enrolled(t, e, "owner", "owner-code-0001")
	raw, _ := json.Marshal(body)
	if rec := c.do(http.MethodPost, "/auth/invites", raw, false); rec.Code != http.StatusForbidden {
		t.Fatalf("without the request header: %d %s", rec.Code, rec.Body)
	}

	// Renewing the session is not signing in again.
	e.clk.advance(sessionTTL - time.Hour)
	mustOK(t, c.me(), "renew")
	rec = c.post("/auth/invites", body)
	refusedWith(t, http.StatusForbidden, codeReauthRequired, rec.Code, rec.Body.String())
	mustOK(t, c.login(k, c.handle()), "sign in again")
	makeInvite(t, c, "owner")
}

// An Xbox sign-in can be withdrawn by the account list; a passkey made from
// it could not.
func TestAnXboxSessionMakesNoInvites(t *testing.T) {
	x := newXboxEnv(t, accounts)
	c := x.client()
	x.signIn(c, xboxtest.Account{XUID: ownerXUID, Gamertag: "O"})
	rec := c.post("/auth/invites", map[string]string{"operator": "owner"})
	refusedWith(t, http.StatusForbidden, codePasskeyRequired, rec.Code, rec.Body.String())
}

// Someone who signs in with Xbox holds no passkey, and their account is in
// use all the same.
func TestNobodyIsInvitedIntoAnXboxAccount(t *testing.T) {
	x := newXboxEnv(t, accounts)
	c := x.client()
	x.invite("owner", "owner-code-0001")
	mustOK(t, c.enrol(newSoftKey(t), "owner", "owner-code-0001"), "enrol")
	rec := c.post("/auth/invites", map[string]string{"operator": "josh"})
	refusedWith(t, http.StatusForbidden, codeInviteForbidden, rec.Code, rec.Body.String())
	makeInvite(t, c, "owner")
}

func TestInvitesAreRateLimited(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	for range issueBurst {
		makeInvite(t, c, "owner")
	}
	rec := c.post("/auth/invites", map[string]string{"operator": "owner"})
	refusedWith(t, http.StatusTooManyRequests, "slow_down", rec.Code, rec.Body.String())
	e.clk.advance(issueRefill)
	makeInvite(t, c, "owner")
}

func TestOneOperatorsInviteLimitDoesNotBlockAnother(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	josh, _ := enrolled(t, e, "josh", "josh-code-0002")
	mustOK(t, e.client().enrol(newSoftKey(t), "owner", makeInvite(t, c, "owner")), "second device")
	for range issueBurst - 1 {
		makeInvite(t, c, "owner")
	}
	for range issueTotalBurst {
		rec := c.post("/auth/invites", map[string]string{"operator": "owner"})
		refusedWith(t, http.StatusTooManyRequests, "slow_down", rec.Code, rec.Body.String())
	}
	for range issueBurst {
		makeInvite(t, josh, "josh")
	}
}

func TestInvitesFromAllOperatorsHaveACeiling(t *testing.T) {
	const ops = 4
	e := newEnv(t)
	var list []Operator
	for i := range ops {
		list = append(list, Operator{ID: fmt.Sprintf("op-%d", i), Name: "Op"})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	e.build(string(raw))
	clients := make([]*client, ops)
	for i, o := range list {
		code := fmt.Sprintf("secret-code-%04d", i)
		e.invite(o.ID, code)
		clients[i], _ = enrolled(t, e, o.ID, code)
	}
	for i := range issueTotalBurst {
		makeInvite(t, clients[i/issueBurst], list[i/issueBurst].ID)
	}
	for range issueBurst {
		rec := clients[ops-1].post("/auth/invites", map[string]string{"operator": list[ops-1].ID})
		refusedWith(t, http.StatusTooManyRequests, "slow_down", rec.Code, rec.Body.String())
	}
	// Long enough for the total to hold one operator's burst again, and too
	// short for an allowance spent on those refusals to have come back.
	e.clk.advance(issueBurst * issueTotalRefill)
	for range issueBurst {
		makeInvite(t, clients[ops-1], list[ops-1].ID)
	}
}

func TestForbiddenInvitesUseNoAllowance(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	enrolled(t, e, "josh", "josh-code-0002")
	for range issueBurst + 1 {
		rec := c.post("/auth/invites", map[string]string{"operator": "josh"})
		refusedWith(t, http.StatusForbidden, codeInviteForbidden, rec.Code, rec.Body.String())
	}
	for range issueBurst {
		makeInvite(t, c, "owner")
	}
}

func TestTheLimitCountsTheInviterNotTheInvited(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	targets := []string{"owner", "josh"}
	for i := range issueBurst {
		makeInvite(t, c, targets[i%len(targets)])
	}
	rec := c.post("/auth/invites", map[string]string{"operator": targets[issueBurst%len(targets)]})
	refusedWith(t, http.StatusTooManyRequests, "slow_down", rec.Code, rec.Body.String())
}

func TestAnUnreadableIssuedFileDoesNotStopTheConsole(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(e.data, "invites-issued.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.build(opJSON)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	mustOK(t, e.client().enrol(newSoftKey(t), "owner", makeInvite(t, c, "owner")), "enrol")
}

func TestSigningOutWithdrawsUnusedInvites(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	code := makeInvite(t, c, "owner")
	mustOK(t, c.post("/auth/logout", map[string]string{}), "sign out")
	rec := e.client().enrol(newSoftKey(t), "owner", code)
	refusedWith(t, http.StatusForbidden, codeInviteRefused, rec.Code, rec.Body.String())
}

func TestPasskeysRecordWhichOneInvitedThem(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	// The file is ordered by creation time, so equal times would order at random.
	e.clk.advance(time.Second)
	mustOK(t, e.client().enrol(newSoftKey(t), "owner", makeInvite(t, c, "owner")), "second device")
	raw, err := os.ReadFile(filepath.Join(e.data, "passkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []Passkey
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 2 {
		t.Fatalf("passkeys.json: %v %s", err, raw)
	}
	if list[0].InvitedBy != "" || list[0].Name != KeyOf(list[0].ID) || list[1].InvitedBy != list[0].Name {
		t.Fatalf("the second should name the first: %s", raw)
	}
}
