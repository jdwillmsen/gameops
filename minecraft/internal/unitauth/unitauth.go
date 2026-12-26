// Package unitauth says who is calling a route a unit calls: which unit, of
// which world, and by which kind of token. The work, lifecycle and squad
// routes all ask it, so that none of them takes a unit's word for who it is.
package unitauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Kind is the sort of token a caller showed.
type Kind string

const (
	// KindShared is the one token every unit holds. It names nobody.
	KindShared Kind = "shared"
	// KindUnit is a token derived from a world's current key, and
	// KindPrevious one derived from the key being rotated out.
	KindUnit     Kind = "unit"
	KindPrevious Kind = "unit_previous"
)

// Trainer is the subject of the token the training tools hold. A unit id
// cannot take this shape, so the two never collide.
const Trainer = "_trainer"

const (
	tokenPrefix = "crew1"
	// A shorter key is a truncated or hand-typed one.
	minKeyLen      = 32
	previousSuffix = ".previous"
)

// Reason codes of a refusal.
const (
	CodeRejected      = "token_rejected"
	CodeWorldMismatch = "world_mismatch"
	CodeUnitMismatch  = "unit_mismatch"
	CodeSquadMismatch = "squad_mismatch"
	CodeNotAllowed    = "not_allowed"
)

// Token is the token of subject in world under key.
func Token(key, world, subject string) string {
	return tokenPrefix + "." + world + "." + subject + "." + hex.EncodeToString(mac(key, world, subject))
}

func mac(key, world, subject string) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(world + "/" + subject))
	return h.Sum(nil)
}

// Keys are one world's keys. Previous is set only while a key is rotated, so
// that units still holding its tokens are not cut off.
type Keys struct{ Current, Previous string }

// LoadKeys reads a directory holding a file per world, named for it, and
// optionally that name with ".previous". A key too short to use is left out and
// reported, so one bad file does not take the other worlds with it.
func LoadKeys(dir string) (map[string]Keys, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]Keys{}
	var bad []error
	for _, e := range entries {
		name := e.Name()
		// A mounted Secret keeps its real files in dot directories.
		if strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			bad = append(bad, err)
			continue
		}
		key := strings.TrimSpace(string(raw))
		if len(key) < minKeyLen {
			bad = append(bad, fmt.Errorf("key file %q is shorter than %d characters", name, minKeyLen))
			continue
		}
		world, previous := strings.CutSuffix(name, previousSuffix)
		k := out[world]
		if previous {
			k.Previous = key
		} else {
			k.Current = key
		}
		out[world] = k
	}
	return out, errors.Join(bad...)
}

// Declared is the world and squad a unit is declared to be in.
type Declared func(unit string) (world, squad string, ok bool)

// Config is what an Auth checks callers against. It is read, never changed.
type Config struct {
	// Shared is the token all units hold; empty accepts none.
	Shared string
	// Keys are the per-world keys; empty accepts no derived token.
	Keys map[string]Keys
	// Declared is needed with Keys.
	Declared Declared
	// SquadInWorld reports that a squad is declared, and in that world alone.
	// Nil lets no trainer at any squad.
	SquadInWorld func(squad, world string) bool
	// OnUse hears which kind a unit used, once until it changes.
	OnUse func(unit string, kind Kind)
}

// Auth checks the callers of the unit routes.
type Auth struct {
	cfg    Config
	shared [sha256.Size]byte

	mu   sync.Mutex
	used map[string]Kind
}

// New builds an Auth.
func New(cfg Config) *Auth {
	return &Auth{cfg: cfg, shared: sha256.Sum256([]byte(cfg.Shared)), used: map[string]Kind{}}
}

// Enabled reports that some token could be accepted. Without one the unit
// routes are left out rather than mounted to refuse.
func (a *Auth) Enabled() bool { return a.cfg.Shared != "" || len(a.cfg.Keys) > 0 }

// Caller is an accepted caller. Unit, World and Squad are empty for the shared
// token, which names nobody.
type Caller struct {
	Kind               Kind
	Unit, World, Squad string
	trainer            bool
}

// Authenticate answers the request itself when it does not come from an
// accepted caller.
func (a *Auth) Authenticate(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	// Only the cluster-internal path is meant to reach the unit routes.
	if r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(w, r)
		return Caller{}, false
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		refuse(w, http.StatusUnauthorized, CodeRejected)
		return Caller{}, false
	}
	sum := sha256.Sum256([]byte(token))
	if a.cfg.Shared != "" && subtle.ConstantTimeCompare(sum[:], a.shared[:]) == 1 {
		return Caller{Kind: KindShared}, true
	}
	c, code := a.derived(token)
	switch code {
	case "":
		return c, true
	case CodeRejected:
		refuse(w, http.StatusUnauthorized, code)
	default:
		refuse(w, http.StatusForbidden, code)
	}
	return Caller{}, false
}

func (a *Auth) derived(token string) (Caller, string) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != tokenPrefix {
		return Caller{}, CodeRejected
	}
	world, subject := parts[1], parts[2]
	got, err := hex.DecodeString(parts[3])
	keys, known := a.cfg.Keys[world]
	if err != nil || !known {
		return Caller{}, CodeRejected
	}
	var kind Kind
	switch {
	case keys.Current != "" && hmac.Equal(got, mac(keys.Current, world, subject)):
		kind = KindUnit
	case keys.Previous != "" && hmac.Equal(got, mac(keys.Previous, world, subject)):
		kind = KindPrevious
	default:
		return Caller{}, CodeRejected
	}
	if subject == Trainer {
		return Caller{Kind: kind, World: world, trainer: true}, ""
	}
	if a.cfg.Declared == nil {
		return Caller{}, CodeRejected
	}
	declaredWorld, squad, ok := a.cfg.Declared(subject)
	switch {
	case !ok:
		return Caller{}, CodeRejected
	case declaredWorld != world:
		return Caller{}, CodeWorldMismatch
	}
	return Caller{Kind: kind, Unit: subject, World: world, Squad: squad}, ""
}

// Speak lets c act as unit, which the caller has checked is on the roster. A
// unit's own token speaks for it alone. It answers the request when refusing.
func (a *Auth) Speak(w http.ResponseWriter, c Caller, unit string) bool {
	switch {
	case c.Kind == KindShared:
	case c.trainer:
		refuse(w, http.StatusForbidden, CodeNotAllowed)
		return false
	case c.Unit != unit:
		refuse(w, http.StatusForbidden, CodeUnitMismatch)
		return false
	}
	a.note(unit, c.Kind)
	return true
}

// Read lets c see what a squad is told: a unit only its own squad's, a trainer
// only its world's.
func (a *Auth) Read(w http.ResponseWriter, c Caller, squad string) bool {
	switch {
	case c.Kind == KindShared:
	case c.trainer:
		return a.trains(w, c, squad)
	case c.Squad != squad:
		refuse(w, http.StatusForbidden, CodeSquadMismatch)
		return false
	}
	return true
}

// Train lets c set how a squad fights, which no unit does.
func (a *Auth) Train(w http.ResponseWriter, c Caller, squad string) bool {
	switch {
	case c.Kind == KindShared:
		return true
	case c.trainer:
		return a.trains(w, c, squad)
	}
	refuse(w, http.StatusForbidden, CodeNotAllowed)
	return false
}

func (a *Auth) trains(w http.ResponseWriter, c Caller, squad string) bool {
	if a.cfg.SquadInWorld != nil && a.cfg.SquadInWorld(squad, c.World) {
		return true
	}
	refuse(w, http.StatusForbidden, CodeWorldMismatch)
	return false
}

func (a *Auth) note(unit string, kind Kind) {
	if a.cfg.OnUse == nil {
		return
	}
	a.mu.Lock()
	changed := a.used[unit] != kind
	a.used[unit] = kind
	a.mu.Unlock()
	if changed {
		a.cfg.OnUse(unit, kind)
	}
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"reason_code": code})
}
