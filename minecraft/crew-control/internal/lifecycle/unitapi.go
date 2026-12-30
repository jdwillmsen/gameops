package lifecycle

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

const (
	// HeartbeatEvery is what a unit is told to heartbeat at.
	HeartbeatEvery = 15 * time.Second
	maxReportLen   = 4 << 10
)

// roleCapabilities is the most each role may claim. The roles a unit may hold
// are the declaration's, so one not listed here gets only what all do.
var roleCapabilities = map[string][]string{
	"miner": {"mine"}, "chopper": {"fell"}, "hauler": {"haul"}, "shaft": {"shaft"},
	"warrior": {"fight"}, "mender": {"repair"}, "builder": {"build"},
}

var commonCapabilities = []string{"deposit", "camera", CapabilityDrain, chestclaim.Capability}

// allowed is the claimed capabilities the role permits.
func allowed(role string, claimed []string) []string {
	var out []string
	for _, c := range append(slices.Clone(roleCapabilities[role]), commonCapabilities...) {
		if slices.Contains(claimed, c) {
			out = append(out, c)
		}
	}
	return out
}

var (
	// labelShape keeps a unit's version strings safe to store and show.
	labelShape  = regexp.MustCompile(`^[A-Za-z0-9._+-]{0,64}$`)
	playerShape = regexp.MustCompile(`^-?[0-9]{0,20}$`)
)

// Declaration is what a unit's hello is checked against.
type Declaration struct {
	Unit
	KitRev, Rev string
}

// Guard mounts a route a unit calls, and hands it the unit id once the caller
// is let in.
type Guard interface {
	HandleUnit(pattern string, h func(http.ResponseWriter, *http.Request, string))
}

// UnitAPI serves the lifecycle routes a unit calls.
type UnitAPI struct {
	Tracker  *Tracker
	Declared func(id string) (Declaration, bool)
	// Wake ends the unit's held poll, so work kept back while it was not
	// ready goes out at once.
	Wake func(unit string)
	// OnHello is told what an accepted hello said the unit can do.
	OnHello func(unit string, capabilities []string)
	Log     *logging.Logger
}

func (a *UnitAPI) Mount(g Guard) {
	g.HandleUnit("POST /v1/units/{id}/hello", a.hello)
	g.HandleUnit("POST /v1/units/{id}/phase", a.phase)
}

type helloBody struct {
	World        string   `json:"world"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	Squad        string   `json:"squad"`
	SessionID    string   `json:"session_id"`
	CrewVersion  string   `json:"crew_version"`
	Build        string   `json:"build"`
	Phase        Phase    `json:"phase"`
	ReasonCode   string   `json:"reason_code"`
	Capabilities []string `json:"capabilities"`
	KitRev       string   `json:"kit_rev"`
	Server       struct {
		Version  string `json:"version"`
		Protocol int    `json:"protocol"`
	} `json:"server"`
	Player struct {
		UniqueID string `json:"unique_id"`
	} `json:"player"`
}

type answer struct {
	State       State  `json:"state"`
	World       string `json:"world"`
	HeartbeatS  int    `json:"heartbeat_s"`
	Drain       bool   `json:"drain"`
	RegistryRev string `json:"registry_rev"`
	// WasReady tells a restarted unit that it has been in service before, so
	// a failed kit visit need not keep it out.
	WasReady bool `json:"was_ready"`
}

// Code is a unit's reason code, one outside the catalogue read as other so
// that nothing a unit sends is stored or shown as is.
func Code(s string) string {
	if s == "" || events.KnownReasonCode(s) {
		return s
	}
	return "other"
}

// read decodes one report. Unknown fields are ignored, so that a unit newer
// than this service is still registered.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxReportLen))
	err := dec.Decode(into)
	if err == nil {
		if _, e := dec.Token(); !errors.Is(e, io.EOF) {
			err = errors.New("trailing data")
		}
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
	case err != nil:
		http.Error(w, "bad report", http.StatusBadRequest)
	}
	return err == nil
}

func (a *UnitAPI) refuse(w http.ResponseWriter, unit string, status int, code, field string) {
	if a.Log != nil {
		a.Log.Warn("hello_refused", logging.Fields{"unit": unit, "reason_code": code, "field": field})
	}
	out := map[string]string{"reason_code": code}
	if field != "" {
		out["field"] = field
	}
	reply(w, status, out)
}

// differs reports a claim that contradicts the declaration. Either side may
// say nothing: CREW_UNITS declares no role, and a unit is not told its world.
func differs(claimed, declared string) bool {
	return claimed != "" && declared != "" && claimed != declared
}

func (a *UnitAPI) hello(w http.ResponseWriter, r *http.Request, unit string) {
	var in helloBody
	if !read(w, r, &in) {
		return
	}
	switch {
	case events.CleanSession(in.SessionID) == "" || !in.Phase.Valid() || in.Name == "":
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	case !labelShape.MatchString(in.CrewVersion) || !labelShape.MatchString(in.Build) ||
		!labelShape.MatchString(in.KitRev) || !labelShape.MatchString(in.Server.Version) ||
		!playerShape.MatchString(in.Player.UniqueID) || in.Server.Protocol < 0:
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	}
	d, ok := a.Declared(unit)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if differs(in.World, d.World) {
		a.refuse(w, unit, http.StatusForbidden, "world_mismatch", "")
		return
	}
	for _, f := range []struct{ field, claimed, declared string }{
		{"name", in.Name, d.Name}, {"role", in.Role, d.Role}, {"squad", in.Squad, d.Squad},
	} {
		if differs(f.claimed, f.declared) {
			a.refuse(w, unit, http.StatusConflict, "declaration_mismatch", f.field)
			return
		}
	}
	if differs(in.KitRev, d.KitRev) && a.Log != nil {
		a.Log.Warn("kit_rev_mismatch", logging.Fields{"unit": unit, "unit_rev": in.KitRev, "world_rev": strconv.Quote(d.KitRev)})
	}
	capabilities := allowed(d.Role, in.Capabilities)
	state, err := a.Tracker.Hello(unit, in.SessionID, in.Phase, Code(in.ReasonCode), Facts{
		CrewVersion: events.CleanVersion(in.CrewVersion), Build: in.Build, KitRev: in.KitRev,
		ServerVersion: in.Server.Version, Protocol: in.Server.Protocol, PlayerID: in.Player.UniqueID,
		Capabilities: capabilities,
	}, time.Now())
	if err == nil && a.OnHello != nil {
		a.OnHello(unit, capabilities)
	}
	a.answer(w, d, state, err)
}

func (a *UnitAPI) phase(w http.ResponseWriter, r *http.Request, unit string) {
	var in struct {
		SessionID  string `json:"session_id"`
		Phase      Phase  `json:"phase"`
		ReasonCode string `json:"reason_code"`
	}
	if !read(w, r, &in) {
		return
	}
	if events.CleanSession(in.SessionID) == "" || !in.Phase.Valid() {
		http.Error(w, "bad report", http.StatusBadRequest)
		return
	}
	d, ok := a.Declared(unit)
	if !ok {
		http.NotFound(w, r)
		return
	}
	state, err := a.Tracker.Phase(unit, in.SessionID, in.Phase, Code(in.ReasonCode), time.Now())
	a.answer(w, d, state, err)
}

func (a *UnitAPI) answer(w http.ResponseWriter, d Declaration, state State, err error) {
	switch {
	case errors.Is(err, ErrNoHello):
		reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case err != nil:
		reply(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if state.InService() && a.Wake != nil {
		a.Wake(d.ID)
	}
	rec, _ := a.Tracker.Get(d.ID)
	reply(w, http.StatusOK, answer{State: state, World: d.World, WasReady: rec.EverReady,
		HeartbeatS: int(HeartbeatEvery / time.Second), RegistryRev: d.Rev})
}
