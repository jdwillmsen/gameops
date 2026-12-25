package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

var errUseUnsaved = errors.New("the passkey's use could not be saved")

const (
	checkPasskey = "passkey"
	checkXbox    = "xbox"

	removeBurst  = 5
	removeRefill = time.Minute

	codeUnknownPasskey = "unknown_passkey"
	codeListChanged    = "list_changed"
	codeLastPasskey    = "last_passkey"
	codeHistoryBroken  = "history_unreadable"
)

type inviterView struct {
	Name     string `json:"name"`
	Operator string `json:"operator,omitempty"`
	Removed  bool   `json:"removed,omitempty"`
}

type passkeyView struct {
	Name         string     `json:"name"`
	Operator     string     `json:"operator"`
	OperatorName string     `json:"operatorName"`
	Created      time.Time  `json:"created"`
	LastUsed     *time.Time `json:"lastUsed"`
	// InvitedBy is absent for one made from the invites Secret, or before
	// inviters were recorded.
	InvitedBy  *inviterView `json:"invitedBy"`
	Current    bool         `json:"current"`
	Removes    []string     `json:"removes"`
	LeavesNone bool         `json:"leavesNone"`
}

func (a *Auth) listed(op string) bool {
	_, ok := a.operator(op)
	return ok
}

func (a *Auth) operatorName(id string) string {
	if o, ok := a.operator(id); ok {
		return o.Name
	}
	return id
}

// stillSignedIn answers for a request whose session ended while its body was
// being read.
func (a *Auth) stillSignedIn(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := a.Operator(r); ok {
		return true
	}
	fail(w, http.StatusUnauthorized, "signed_out")
	return false
}

func (a *Auth) withoutPasskeys() (out []string) {
	for _, o := range a.ops {
		if len(a.keys.Existing(o.ID)) == 0 {
			out = append(out, o.ID)
		}
	}
	return out
}

// removeCheck is how this sign-in proves itself again before a removal: a
// passkey session by using that passkey, so a stolen cookie is not enough; an
// Xbox session, which has none, by being recent.
func (a *Auth) removeCheck(s session) (check, blocked string) {
	if s.Via == "" {
		return checkPasskey, ""
	}
	if a.now().Sub(time.Unix(s.started(), 0)) > issueFreshFor {
		return checkXbox, codeReauthRequired
	}
	return checkXbox, ""
}

func (a *Auth) listPasskeys(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.current(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	held, trusted, err := a.keys.Inventory(a.listed)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal")
		return
	}
	out := []passkeyView{}
	for _, k := range held {
		v := passkeyView{
			Name: k.Name, Operator: k.Operator, OperatorName: a.operatorName(k.Operator), Created: k.Created,
			Current: s.Via == "" && s.Key == k.Name, Removes: k.Removes, LeavesNone: k.LeavesNone,
		}
		if !k.LastUsed.IsZero() {
			v.LastUsed = &k.LastUsed
		}
		if k.InvitedBy != "" {
			v.InvitedBy = &inviterView{Name: k.InvitedBy, Operator: k.Inviter.Operator, Removed: !k.InviterHeld}
		}
		out = append(out, v)
	}
	check, blocked := a.removeCheck(s)
	if !trusted {
		blocked = codeHistoryBroken
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": out, "check": check, "blocked": blocked})
}

// remover is the session of a request that may remove passkeys. The origin is
// checked as well as the header every POST needs.
func (a *Auth) remover(w http.ResponseWriter, r *http.Request) (session, bool) {
	if !stateChanging(r) {
		rejectStateChanging(w, r)
		return session{}, false
	}
	if r.Header.Get("Origin") != a.origin {
		fail(w, http.StatusForbidden, "bad_request")
		return session{}, false
	}
	s, _, ok := a.current(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return session{}, false
	}
	return s, true
}

// allowRemoval limits each passkey apart, so that one in the wrong hands
// cannot use up the turns of the passkey removing it.
func (a *Auth) allowRemoval(key string) bool {
	a.lmu.Lock()
	b := a.removeLimits[key]
	if b == nil {
		b = &bucket{burst: removeBurst, refill: removeRefill}
		a.removeLimits[key] = b
	}
	a.lmu.Unlock()
	return b.Allow(a.now())
}

func (a *Auth) removalRefused(w http.ResponseWriter, s session, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.Is(err, ErrUnknownKey):
		status, code = http.StatusNotFound, codeUnknownPasskey
	case errors.Is(err, ErrListChanged):
		status, code = http.StatusConflict, codeListChanged
	case errors.Is(err, ErrLastPasskey):
		status, code = http.StatusConflict, codeLastPasskey
	case errors.Is(err, ErrActorGone):
		status, code = http.StatusUnauthorized, "signed_out"
	case errors.Is(err, errLineageUnknown):
		status, code = http.StatusConflict, codeHistoryBroken
	}
	a.event("passkey_removal_refused", logging.Fields{"operator": s.Op, "reason": code})
	fail(w, status, code)
}

func (a *Auth) removeOptions(w http.ResponseWriter, r *http.Request) {
	s, ok := a.remover(w, r)
	if !ok {
		return
	}
	check, blocked := a.removeCheck(s)
	if blocked != "" {
		fail(w, http.StatusForbidden, blocked)
		return
	}
	if !a.allowRemoval(s.Key) {
		fail(w, http.StatusTooManyRequests, "slow_down")
		return
	}
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	if !a.stillSignedIn(w, r) {
		return
	}
	var req struct {
		Passkey string   `json:"passkey"`
		Expect  []string `json:"expect"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Passkey == "" || len(req.Expect) == 0 {
		fail(w, http.StatusBadRequest, "bad_body")
		return
	}
	q := removal{target: req.Passkey, expect: req.Expect, listed: a.listed}
	if check == checkPasskey {
		q.actor = s.Key
	}
	if err := a.keys.CanRemove(q); err != nil {
		a.removalRefused(w, s, err)
		return
	}
	cer := &ceremony{kind: kindRemove, op: s.Op, removal: q, by: s}
	if check == checkXbox {
		a.start(w, r, cer)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	u, ok := a.holder(s)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	assertion, data, err := a.wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal")
		return
	}
	data.Expires = time.Time{}
	cer.session = *data
	a.start(w, r, cer)
	writeJSON(w, http.StatusOK, assertion)
}

// holder is the session's own passkey and no other, as WebAuthn wants it.
func (a *Auth) holder(s session) (waUser, bool) {
	op, ok := a.operator(s.Op)
	if !ok {
		return waUser{}, false
	}
	keys := a.keys.Existing(s.Op)
	i := slices.IndexFunc(keys, func(k Passkey) bool { return KeyOf(k.ID) == s.Key })
	if i < 0 {
		return waUser{}, false
	}
	return waUser{handle: keys[i].UserHandle, op: op, keys: keys[i : i+1]}, true
}

// proven checks the answer to a removal's passkey prompt and records the use
// as a sign-in does, counter and all.
func (a *Auth) proven(s session, data webauthn.SessionData, body []byte) error {
	u, ok := a.holder(s)
	if !ok {
		return ErrUnknownKey
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return err
	}
	cd := parsed.Response.CollectedClientData
	if cd.Type != protocol.AssertCeremony || cd.Origin != a.origin || cd.CrossOrigin || cd.TopOrigin != "" {
		return errors.New("client data")
	}
	cred, err := a.wa.ValidateLogin(u, data, parsed)
	if err != nil {
		return err
	}
	flags := parsed.Response.AuthenticatorData.Flags
	_, err = a.keys.Use(cred.ID, parsed.Response.AuthenticatorData.Counter, flags.HasBackupEligible(), flags.HasBackupState())
	if err != nil && !errors.Is(err, ErrCounter) && !errors.Is(err, ErrUnknownKey) {
		return errors.Join(errUseUnsaved, err)
	}
	return err
}

func (a *Auth) removeFinish(w http.ResponseWriter, r *http.Request) {
	s, ok := a.remover(w, r)
	if !ok {
		return
	}
	cer, ok := a.take(w, r, kindRemove)
	if !ok || cer.by.Op != s.Op || cer.by.Key != s.Key || cer.by.Via != s.Via {
		fail(w, http.StatusBadRequest, "ceremony_expired")
		return
	}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	if !a.stillSignedIn(w, r) {
		return
	}
	check, blocked := a.removeCheck(s)
	if blocked != "" {
		fail(w, http.StatusForbidden, blocked)
		return
	}
	if check == checkPasskey {
		if err := a.proven(s, cer.session, body); errors.Is(err, errUseUnsaved) {
			a.removalRefused(w, s, err)
			return
		} else if err != nil {
			a.event("passkey_removal_refused", logging.Fields{"operator": s.Op, "reason": "passkey_check"})
			fail(w, http.StatusForbidden, "passkey_refused")
			return
		}
	}
	q := cer.removal
	// Asked again under the store's lock, so that a sign-out either refuses
	// the removal or comes after it. Only the cookie is read there: Operator
	// would take that lock again.
	q.live = func() bool {
		_, ok := a.verify(r)
		return ok
	}
	removed, err := a.keys.Remove(q)
	if err != nil {
		a.removalRefused(w, s, err)
		return
	}
	// An invite from a removed passkey no longer stands whether or not this
	// write works, so a failure is logged and the removal holds. An invite for
	// someone now left with no passkey is dropped too: it stopped standing when
	// they got one, and would start to again.
	bare := a.withoutPasskeys()
	if err := a.invites.drop(func(op string, in issued) bool {
		return slices.Contains(removed, in.ByKey) || slices.Contains(bare, op)
	}); err != nil {
		a.event("invite_withdraw_failed", logging.Fields{"operator": s.Op})
	}
	signedOut := s.Via == "" && slices.Contains(removed, s.Key)
	if signedOut {
		clearCookie(w, SessionCookie)
	}
	a.event("passkeys_removed", logging.Fields{
		"operator": s.Op, "key": s.Key, "check": check, "passkey": cer.removal.target,
		"count": len(removed), "removed": removed,
	})
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed, "signedOut": signedOut})
}
