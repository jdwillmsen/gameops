// Package auth is crew-control's own operator sign-in: operators listed in
// the environment enrol a passkey with a one-time invite, and a signed
// cookie carries the session. Every request re-checks that the operator is
// still listed and the passkey still exists.
package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

const (
	requestHeader = "X-Crew-Request"
	defaultData   = "/data"
	maxBody       = 64 << 10
)

type Config struct {
	// Origin is PUBLIC_ORIGIN; its host is the WebAuthn RP ID.
	Origin string
	// DataDir holds session.key, passkeys.json, invites-used.json and
	// invites-issued.json.
	DataDir string
	// Operators is the CREW_OPERATORS JSON.
	Operators  string
	InvitesDir string
	// Xbox adds signing in with an Xbox account; the zero value leaves it off.
	Xbox XboxConfig
	Now  func() time.Time
	Log  *logging.Logger
}

type Auth struct {
	enabled bool
	origin  string
	rpID    string
	ops     []Operator
	key     []byte
	keys    *Passkeys
	invites *Invites
	wa      *webauthn.WebAuthn
	now     func() time.Time
	// bodyTimeout replaces the constant of the same name in tests.
	bodyTimeout time.Duration
	noDeadline  sync.Once
	log         *logging.Logger
	reports     *reportLimit
	xbox        *xboxLogin
	revoked     *revocations

	issueLimit map[string]*bucket // by operator, filled at start and only read after
	issueTotal *bucket

	lmu          sync.Mutex
	removeLimits map[string]*bucket // by the passkey or account asking

	cmu sync.Mutex
	cer map[string]*ceremony
}

// Disabled is the auth of a deployment with no sign-in configured: nobody
// is an operator and every protected route answers 401.
func Disabled() *Auth { return &Auth{} }

func (a *Auth) Enabled() bool { return a != nil && a.enabled }

// New returns a disabled Auth, not an error, when the origin or the operator
// list is empty: that is how a deployment without sign-in is configured.
func New(cfg Config) (*Auth, error) {
	ops, err := ParseOperators(cfg.Operators)
	if err != nil {
		return nil, err
	}
	if cfg.Origin == "" || len(ops) == 0 {
		return Disabled(), nil
	}
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() != u.Host || u.Host != lower(u.Host) ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || cfg.Origin != "https://"+u.Host {
		return nil, errors.New("PUBLIC_ORIGIN must be https://host in lower case, with no port or path")
	}
	dir := cfg.DataDir
	if dir == "" {
		dir = defaultData
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	key, err := loadSessionKey(filepath.Join(dir, "session.key"))
	if err != nil {
		return nil, err
	}
	keys, err := loadPasskeys(filepath.Join(dir, "passkeys.json"), now)
	if err != nil {
		return nil, err
	}
	keys.onBroken = func() {
		if cfg.Log != nil {
			cfg.Log.Info("passkeys_unreadable", logging.Fields{})
		}
	}
	keys.onLineage = func(err error) {
		if cfg.Log != nil {
			cfg.Log.Warn("passkey_lineage_unsaved", logging.Fields{"error": err.Error()})
		}
	}
	// Again, so a failure at start is written down.
	keys.recall()
	invites, err := loadInvites(cfg.InvitesDir, filepath.Join(dir, "invites-used.json"), now)
	if err != nil {
		return nil, err
	}
	invites.loadIssued(filepath.Join(dir, "invites-issued.json"), cfg.Log)
	wa, err := webauthn.New(&webauthn.Config{RPID: u.Host, RPDisplayName: "Crew console", RPOrigins: []string{cfg.Origin}})
	if err != nil {
		return nil, err
	}
	login, err := newXboxLogin(cfg.Xbox, cfg.Origin, ops, key, now)
	if err != nil {
		return nil, err
	}
	a := &Auth{enabled: true, origin: cfg.Origin, rpID: u.Host, ops: ops, key: key, keys: keys, invites: invites, wa: wa,
		now: now, log: cfg.Log, reports: &reportLimit{now: now}, xbox: login, revoked: loadRevocations(filepath.Join(dir, "signed-out.json"), now, cfg.Log), cer: map[string]*ceremony{},
		issueLimit: map[string]*bucket{}, issueTotal: &bucket{burst: issueTotalBurst, refill: issueTotalRefill},
		removeLimits: map[string]*bucket{}}
	for _, o := range ops {
		a.issueLimit[o.ID] = &bucket{burst: issueBurst, refill: issueRefill}
	}
	invites.stands = a.inviteStands
	return a, nil
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func (a *Auth) operator(id string) (Operator, bool) {
	for _, o := range a.ops {
		if o.ID == id {
			return o, true
		}
	}
	return Operator{}, false
}

func (a *Auth) event(name string, fields logging.Fields) {
	if a.log != nil {
		a.log.Info(name, fields)
	}
}

// Operator is the signed-in operator of r. The cookie alone is not enough:
// the operator must still be listed and the passkey it names must still
// exist, so removing either ends the session at the next request.
func (a *Auth) Operator(r *http.Request) (Operator, bool) {
	_, op, ok := a.current(r)
	return op, ok
}

// current is Operator with the session it was read from, for callers that
// need both: a second look at the cookie could straddle a sign-out.
func (a *Auth) current(r *http.Request) (session, Operator, bool) {
	if !a.Enabled() {
		return session{}, Operator{}, false
	}
	s, ok := a.verify(r)
	if !ok {
		return session{}, Operator{}, false
	}
	op, ok := a.operator(s.Op)
	if !ok {
		return session{}, Operator{}, false
	}
	if s.Via == viaXbox {
		return s, op, a.xbox != nil && a.xbox.active(op.ID, s.Key)
	}
	if s.Via != "" || !a.keys.Active(op.ID, s.Key) {
		return session{}, Operator{}, false
	}
	return s, op, true
}

// stateChanging is the CSRF rule for every POST: SameSite=Strict keeps the
// cookie off cross-site requests, and a custom header cannot be sent
// cross-origin without a preflight this server never grants.
func stateChanging(r *http.Request) bool {
	if r.Method != http.MethodPost || r.Header.Get(requestHeader) != "1" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

func rejectStateChanging(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.Header.Get(requestHeader) == "1" {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "json_required")
			return
		}
	}
	fail(w, http.StatusForbidden, "bad_request")
}

// failedRead repeats the error that stopped a body being read early.
type failedRead struct{ err error }

func (f failedRead) Read([]byte) (int, error) { return 0, f.err }

// Require lets a request through only as a signed-in operator's POST.
func (a *Auth) Require(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.boundBody(w, r)
		if !a.Enabled() {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		if !stateChanging(r) {
			rejectStateChanging(w, r)
			return
		}
		if _, ok := a.Operator(r); !ok {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		// The body arrives at the caller's pace, so the session can end while
		// it is read: take it in, then look again. Anything past maxBody, and
		// any read error, still reaches the handler as it would have.
		head, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
		if _, ok := a.Operator(r); !ok {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		// A body cut for being slow runs nothing, since a handler may take
		// what had not arrived for absent.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			fail(w, http.StatusRequestTimeout, "body_timeout")
			return
		}
		rest := io.Reader(r.Body)
		if err != nil {
			rest = failedRead{err}
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), rest), r.Body}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

// Mount registers the /auth routes.
func (a *Auth) Mount(mux *http.ServeMux) {
	if !a.Enabled() {
		return
	}
	mux.HandleFunc("POST /auth/register/options", a.bounded(a.registerOptions))
	mux.HandleFunc("POST /auth/register/finish", a.bounded(a.registerFinish))
	mux.HandleFunc("POST /auth/login/options", a.bounded(a.loginOptions))
	mux.HandleFunc("POST /auth/login/finish", a.bounded(a.loginFinish))
	mux.HandleFunc("POST /auth/logout", a.bounded(a.logout))
	mux.HandleFunc("GET /auth/invites", a.inviteTargets)
	mux.HandleFunc("POST /auth/invites", a.bounded(a.createInvite))
	mux.HandleFunc("GET /auth/passkeys", a.listPasskeys)
	mux.HandleFunc("POST /auth/passkeys/remove/options", a.bounded(a.removeOptions))
	mux.HandleFunc("POST /auth/passkeys/remove", a.bounded(a.removeFinish))
	mux.HandleFunc("POST /auth/report", a.bounded(a.report))
	mux.HandleFunc("GET /auth/me", a.me)
	mux.HandleFunc("GET /auth/methods", a.methods)
	if a.xbox != nil {
		mux.HandleFunc("GET /auth/xbox/start", a.xboxStart)
		mux.HandleFunc("GET "+xboxCallbackPath, a.xboxCallback)
	}
}

func (a *Auth) me(w http.ResponseWriter, r *http.Request) {
	s, op, ok := a.current(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "signed_out")
		return
	}
	s = a.renew(w, s)
	writeJSON(w, http.StatusOK, map[string]any{"operator": op, "expires": s.Exp})
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	if !stateChanging(r) {
		rejectStateChanging(w, r)
		return
	}
	if s, ok := a.verify(r); ok {
		// Every renewed copy of this sign-in carries a later Exp, so the
		// revocation must last to the sign-in's absolute limit.
		a.revoked.add(s.Sid, time.Unix(s.started(), 0).Add(sessionMax).Unix())
		if err := a.invites.Withdraw(s.Key); err != nil {
			a.event("invite_withdraw_failed", logging.Fields{"operator": s.Op})
		}
	}
	clearCookie(w, SessionCookie)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
