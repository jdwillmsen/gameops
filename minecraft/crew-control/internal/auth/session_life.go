package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

const (
	// sessionMax is the longest a sign-in lasts however often it is renewed.
	sessionMax = 30 * 24 * time.Hour
	// A session is renewed once less than half its lifetime is left, so the
	// cookie is not rewritten on every poll.
	renewBelow = sessionTTL / 2
)

func (s session) started() int64 {
	if s.Start != 0 {
		return s.Start
	}
	return s.Iat
}

// revocations remembers signed-out sessions until they would have expired
// anyway. It has no size cap, since dropping a live entry would revive its
// cookie; only a completed sign-in can add one, and each leaves within
// sessionMax. It is kept on disk so a restart does not bring a signed-out
// cookie back to life.
type revocations struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
	log  *logging.Logger
	sids map[string]int64
}

func (r *revocations) warn(event string, err error) {
	if r.log != nil {
		r.log.Warn(event, logging.Fields{"error": err.Error()})
	}
}

func loadRevocations(path string, now func() time.Time, log *logging.Logger) *revocations {
	r := &revocations{path: path, now: now, log: log, sids: map[string]int64{}}
	// A missing or unreadable file starts empty: refusing to start would lock
	// every operator out over a list that only ever shortens a session.
	if raw, err := os.ReadFile(path); err == nil {
		err := json.Unmarshal(raw, &r.sids)
		// A file holding null unmarshals into no map at all.
		if err == nil && r.sids == nil {
			err = errors.New("holds no record")
		}
		if err != nil {
			r.warn("signed_out_unreadable", err)
			r.sids = map[string]int64{}
		}
	} else if !os.IsNotExist(err) {
		r.warn("signed_out_unreadable", err)
	}
	return r
}

func (r *revocations) has(sid string) bool {
	if sid == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	exp, ok := r.sids[sid]
	return ok && r.now().Unix() < exp
}

func (r *revocations) add(sid string, exp int64) {
	if sid == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now().Unix()
	for k, v := range r.sids {
		if v <= now {
			delete(r.sids, k)
		}
	}
	r.sids[sid] = exp
	if raw, err := json.Marshal(r.sids); err == nil {
		if err := writeAtomic(r.path, raw); err != nil {
			r.warn("sign_out_not_saved", err)
		}
	}
}

// renew gives a signed-in session that is past half its life a fresh
// cookie, to the sign-in's absolute limit. Callers have already checked it.
func (a *Auth) renew(w http.ResponseWriter, s session) session {
	now := a.now()
	if time.Unix(s.Exp, 0).Sub(now) >= renewBelow {
		return s
	}
	limit := time.Unix(s.started(), 0).Add(sessionMax)
	exp := now.Add(sessionTTL)
	if exp.After(limit) {
		exp = limit
	}
	if !exp.After(time.Unix(s.Exp, 0)) {
		return s
	}
	s.Iat, s.Exp, s.Start = now.Unix(), exp.Unix(), s.started()
	// Cookies issued before sessions carried an id could not be signed out.
	if s.Sid == "" {
		s.Sid = b64.EncodeToString(randomBytes(12))
	}
	a.setSession(w, s)
	return s
}
