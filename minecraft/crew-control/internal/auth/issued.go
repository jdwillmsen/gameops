package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

const (
	issuedTTL = time.Hour
	// A session lasts for days, and an invite turns it into a passkey that
	// outlives it, so only someone who has just signed in may make one.
	issueFreshFor = 10 * time.Minute
	// Each invite costs a synced write, and nobody needs many. The limit is
	// per operator so that one cannot use up another's.
	issueBurst  = 5
	issueRefill = time.Minute
	// Someone who invites an operator with no way in can enrol as them and
	// hold a second allowance, so all of them together are capped too.
	issueTotalBurst  = 15
	issueTotalRefill = 20 * time.Second
)

const (
	codeReauthRequired  = "reauth_required"
	codePasskeyRequired = "passkey_required"
	codeInviteForbidden = "invite_forbidden"
)

// issued is an invite a signed-in operator made. Only its digest is kept.
type issued struct {
	Hash    string `json:"hash"`
	Expires int64  `json:"expires"`
	// By and ByKey name who made it, so that removing that passkey also
	// withdraws what it handed out.
	By    string `json:"by"`
	ByKey string `json:"byKey"`
}

// loadIssued starts empty when the file is missing or unreadable: refusing to
// start would take the console down over invites that last an hour.
func (iv *Invites) loadIssued(path string, log *logging.Logger) {
	iv.issuedPath, iv.issued = path, map[string]issued{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(raw, &iv.issued)
	}
	if err != nil {
		iv.issued = map[string]issued{}
		if log != nil {
			log.Warn("invites_issued_unreadable", logging.Fields{"error": err.Error()})
		}
	}
}

// issuedMatches reports whether code is the unexpired invite made for op by
// someone who could still make it. Called with the lock held.
func (iv *Invites) issuedMatches(op, code string) bool {
	in, ok := iv.issued[op]
	if !ok || code == "" || iv.now().Unix() >= in.Expires {
		return false
	}
	got := sha256.Sum256([]byte(code))
	want, err := hex.DecodeString(in.Hash)
	if err != nil || subtle.ConstantTimeCompare(want, got[:]) != 1 {
		return false
	}
	return iv.stands != nil && iv.stands(op, in)
}

// issuedBy is the passkey that made code, if it is an issued invite for op.
func (iv *Invites) issuedBy(op, code string) string {
	iv.mu.Lock()
	defer iv.mu.Unlock()
	if !iv.issuedMatches(op, code) {
		return ""
	}
	return iv.issued[op].ByKey
}

// Withdraw ends the unused invites made with any of these passkeys.
func (iv *Invites) Withdraw(byKeys ...string) error {
	return iv.drop(func(_ string, in issued) bool { return slices.Contains(byKeys, in.ByKey) })
}

// drop forgets the unused invites gone picks, by the operator invited and the
// invite.
func (iv *Invites) drop(gone func(op string, in issued) bool) error {
	iv.mu.Lock()
	defer iv.mu.Unlock()
	found := false
	for op, in := range iv.issued {
		if gone(op, in) {
			delete(iv.issued, op)
			found = true
		}
	}
	if !found {
		return nil
	}
	raw, err := json.Marshal(iv.issued)
	if err != nil {
		return err
	}
	return writeAtomic(iv.issuedPath, raw)
}

var errMakerSignedOut = errors.New("the invite's maker signed out")

// Issue makes a fresh invite for op, replacing any earlier one made for them.
// signedIn is asked under the lock Withdraw takes: a sign-out either refuses
// the invite here or withdraws it afterwards.
func (iv *Invites) Issue(op, by, byKey string, signedIn func() bool) (code string, expires time.Time, err error) {
	code = b64.EncodeToString(randomBytes(24))
	expires = iv.now().Add(issuedTTL)

	iv.mu.Lock()
	defer iv.mu.Unlock()
	if !signedIn() {
		return "", time.Time{}, errMakerSignedOut
	}
	next := map[string]issued{}
	for k, v := range iv.issued {
		if iv.now().Unix() < v.Expires {
			next[k] = v
		}
	}
	next[op] = issued{Hash: codeHash(code), Expires: expires.Unix(), By: by, ByKey: byKey}
	raw, err := json.Marshal(next)
	if err != nil {
		return "", time.Time{}, err
	}
	if err := writeAtomic(iv.issuedPath, raw); err != nil {
		return "", time.Time{}, err
	}
	iv.issued = next
	return code, expires, nil
}

// mayInvite says whether by may make an invite for op: always for another
// device of their own, and for someone else only while that operator has no
// way to sign in, so that nobody can add one to an account already in use.
func (a *Auth) mayInvite(by, op string) bool {
	return by == op || (len(a.keys.Existing(op)) == 0 && !a.xbox.lists(op))
}

// inviteStands is asked again when the invite is used, since its maker may
// have been removed, or the person enrolled some other way, in between.
func (a *Auth) inviteStands(op string, in issued) bool {
	_, listed := a.operator(in.By)
	return listed && a.keys.Active(in.By, in.ByKey) && a.mayInvite(in.By, op)
}

// inviter is the session of a request that may make invites, or the code
// saying why it may not.
func (a *Auth) inviter(r *http.Request) (session, int, string) {
	if _, ok := a.Operator(r); !ok {
		return session{}, http.StatusUnauthorized, "signed_out"
	}
	s, _ := a.verify(r)
	if s.Via != "" {
		return s, http.StatusForbidden, codePasskeyRequired
	}
	if a.now().Sub(time.Unix(s.started(), 0)) > issueFreshFor {
		return s, http.StatusForbidden, codeReauthRequired
	}
	return s, http.StatusOK, ""
}

// inviteTargets lists who the signed-in operator may invite, and whether
// this sign-in can do it now.
func (a *Auth) inviteTargets(w http.ResponseWriter, r *http.Request) {
	s, status, code := a.inviter(r)
	if status == http.StatusUnauthorized {
		fail(w, status, code)
		return
	}
	targets := []Operator{}
	for _, o := range a.ops {
		if a.mayInvite(s.Op, o.ID) {
			targets = append(targets, o)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"operators": targets, "blocked": code})
}

// allowIssue takes from the operator's allowance first, so that their refused
// requests take nothing from the total, and gives it back when the total is
// what refuses.
func (a *Auth) allowIssue(op string) bool {
	own := a.issueLimit[op]
	if !own.Allow(a.now()) {
		return false
	}
	if a.issueTotal.Allow(a.now()) {
		return true
	}
	own.refund()
	return false
}

func (b *bucket) refund() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens = min(b.burst, b.tokens+1)
}

func (a *Auth) createInvite(w http.ResponseWriter, r *http.Request) {
	if !stateChanging(r) {
		rejectStateChanging(w, r)
		return
	}
	s, status, code := a.inviter(r)
	if code != "" {
		fail(w, status, code)
		return
	}
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	// The body arrives at the caller's pace, and a sign-in that ended
	// meanwhile must not spend the operator's allowance.
	if _, ok := a.Operator(r); !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	var req struct {
		Operator string `json:"operator"`
	}
	if json.Unmarshal(raw, &req) != nil {
		fail(w, http.StatusBadRequest, "bad_body")
		return
	}
	op, listed := a.operator(req.Operator)
	if !listed || !a.mayInvite(s.Op, op.ID) {
		fail(w, http.StatusForbidden, codeInviteForbidden)
		return
	}
	if len(a.keys.Existing(op.ID)) >= maxPasskeys {
		fail(w, http.StatusConflict, "passkey_limit")
		return
	}
	if !a.allowIssue(s.Op) {
		fail(w, http.StatusTooManyRequests, "slow_down")
		return
	}
	invite, expires, err := a.invites.Issue(op.ID, s.Op, s.Key, func() bool {
		_, ok := a.Operator(r)
		return ok
	})
	if errors.Is(err, errMakerSignedOut) {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	if err != nil {
		a.event("invite_issue_failed", logging.Fields{"operator": s.Op})
		fail(w, http.StatusInternalServerError, "internal")
		return
	}
	a.event("invite_issued", logging.Fields{"operator": s.Op, "key": s.Key, "for": op.ID})
	writeJSON(w, http.StatusOK, map[string]any{"operator": op.ID, "invite": invite, "expires": expires.Unix()})
}
