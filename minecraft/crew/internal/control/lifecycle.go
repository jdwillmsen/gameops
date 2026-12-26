package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
)

const (
	phaseJoining = "joining"
	phaseKitting = "kitting"
	phaseReady   = "ready"
	phaseParked  = "parked"

	reportEvery = time.Second
	// kitWait is how long a unit may be kept from checking its kit, by a task,
	// a fight or the night, before it is ready anyway. It is under the
	// controller's three minute kit budget, so that only a kit visit that
	// failed can run it out.
	kitWait = 2 * time.Minute
)

// Identity is who the unit claims to be; the controller refuses a claim that
// contradicts its registry. World is empty when the unit is not told it.
type Identity struct {
	Name, Role, Squad, World string
	// NeedsKit says the unit's work cannot be done without its kit, so a
	// failed visit keeps it out however long it has been in service.
	NeedsKit bool
}

// Facts is what a unit knows of itself and its server once it has spawned.
type Facts struct {
	CrewVersion, Build, KitRev, ServerVersion string
	Protocol                                  int32
	UniqueID                                  int64
	Capabilities                              []string
}

// Kit is what a unit knows of its own kit. Both are read off the reporting
// goroutine.
type Kit interface {
	// KitSettled says the unit holds what it can get of its kit.
	KitSettled() bool
	// KitFailure is the reason code of the last visit to the kit if it ended in
	// an error, else empty.
	KitFailure() string
	// KitBusy says a visit is under way.
	KitBusy() bool
}

// labelShape is the controller's rule for a version string; one field it
// refuses would refuse the whole hello.
var labelShape = regexp.MustCompile(`^[A-Za-z0-9._+-]{0,64}$`)

func label(s string) string {
	if labelShape.MatchString(s) {
		return s
	}
	return ""
}

// Lifecycle is where the unit has got to in coming into service. The game
// session moves it and the client reports it.
type Lifecycle struct {
	id Identity

	mu    sync.Mutex
	facts *Facts
	ready bool
	since time.Time
	now   func() time.Time
	// readied says the unit has been in service, in this process or as the
	// controller remembers it.
	readied bool
	// degraded is the kit failure the unit is working with.
	degraded string
	// open lifts the standing plan's gate for a controller that will never
	// hear this unit out.
	open bool
	// drain says the unit is being taken out of service.
	drain *drain.Switch
}

// Drain has the lifecycle stop the standing plan, and say the unit is parked,
// as s says. It must be called before the lifecycle is shared.
func (l *Lifecycle) Drain(s *drain.Switch) { l.drain = s }

func NewLifecycle(id Identity) *Lifecycle { return &Lifecycle{id: id, now: time.Now} }

// Spawned records that the unit is in the world, its kit not yet checked.
func (l *Lifecycle) Spawned(f Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.facts, l.ready, l.since, l.degraded = &f, false, l.now(), ""
}

// Left records that the session ended.
func (l *Lifecycle) Left() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.facts, l.ready = nil, false
}

// PlanAllowed reports whether the standing plan may start a task.
func (l *Lifecycle) PlanAllowed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return (l.ready || l.open) && !l.drain.Draining()
}

// check makes a spawned unit ready once its kit is settled, or once it has
// been kept from it long enough. It stays ready for the rest of the session,
// whatever it uses up afterwards. A unit that has worked before goes back to
// work after a failed visit too, degraded until one succeeds: a restart puts
// every unit through here, and one broken chest must not idle them all.
func (l *Lifecycle) check(kit Kit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.facts == nil {
		return
	}
	// Busy is read first: a visit that has just ended has its result in place.
	busy, settled, failure := kit.KitBusy(), kit.KitSettled(), kit.KitFailure()
	switch {
	case l.ready:
		if failure == "" || settled {
			l.degraded = ""
		}
	case settled:
		l.ready = true
	case l.now().Sub(l.since) < kitWait || busy:
	case failure == "":
		l.ready = true
	case l.readied && !l.id.NeedsKit:
		l.ready, l.degraded = true, failure
	}
	l.readied = l.readied || l.ready
}

// remember takes the controller's word that the unit has been in service,
// which a restarted process does not know.
func (l *Lifecycle) remember(wasReady bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readied = l.readied || wasReady
}

func (l *Lifecycle) snapshot() (phase, degraded string, facts *Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	// A unit still in the world has not finished leaving it.
	case l.facts == nil && l.drain.Parked():
		return phaseParked, "", nil
	case l.facts == nil:
		return phaseJoining, "", nil
	// A draining unit is given no kit, so it must not have to wait for one to
	// be handed the task that empties it.
	case l.ready || l.drain.Draining() && !l.drain.Parked():
		return phaseReady, l.degraded, l.facts
	}
	return phaseKitting, "", l.facts
}

func (l *Lifecycle) setOpen(open bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = open
}

// Report has the client register the unit, heartbeat and report its phases.
// It must be called before Run.
func (c *Client) Report(l *Lifecycle, kit Kit) {
	c.life, c.kit = l, kit
}

type helloBody struct {
	World        string   `json:"world,omitempty"`
	Name         string   `json:"name"`
	Role         string   `json:"role,omitempty"`
	Squad        string   `json:"squad,omitempty"`
	SessionID    string   `json:"session_id"`
	CrewVersion  string   `json:"crew_version,omitempty"`
	Build        string   `json:"build,omitempty"`
	Phase        string   `json:"phase"`
	ReasonCode   string   `json:"reason_code,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	KitRev       string   `json:"kit_rev,omitempty"`
	Server       struct {
		Version  string `json:"version,omitempty"`
		Protocol int32  `json:"protocol,omitempty"`
	} `json:"server"`
	Player struct {
		UniqueID string `json:"unique_id,omitempty"`
	} `json:"player"`
}

func helloOf(id Identity, session, phase, degraded string, f Facts) helloBody {
	b := helloBody{World: id.World, Name: id.Name, Role: id.Role, Squad: id.Squad, SessionID: session,
		CrewVersion: label(f.CrewVersion), Build: label(f.Build), KitRev: label(f.KitRev), Phase: phase, ReasonCode: degraded, Capabilities: f.Capabilities}
	b.Server.Version, b.Server.Protocol = label(f.ServerVersion), f.Protocol
	b.Player.UniqueID = strconv.FormatInt(f.UniqueID, 10)
	return b
}

// reportLifecycle says hello once a session is in the world and reports each
// phase after. A controller restart loses what it was told, so a reconnect to
// it says hello again.
func (c *Client) reportLifecycle(ctx context.Context) {
	var (
		b            backoff
		wait         = reportEvery
		hello, sent  string
		sentDegraded string
	)
	for c.sleep(ctx, wait) {
		wait = reportEvery
		c.life.check(c.kit)
		if c.rehello.Swap(false) {
			hello = ""
		}
		session := sessionid.Current()
		phase, degraded, facts := c.life.snapshot()
		if facts == nil || session == "" {
			continue
		}
		var (
			status int
			err    error
		)
		saying := hello != session
		var answer struct {
			WasReady bool `json:"was_ready"`
		}
		switch {
		case saying:
			status, err = c.postJSON(ctx, "hello", helloOf(c.life.id, session, phase, degraded, *facts), &answer)
		case sent != phase || sentDegraded != degraded:
			body := map[string]string{"session_id": session, "phase": phase}
			if degraded != "" {
				body["reason_code"] = degraded
			}
			status, err = c.postJSON(ctx, "phase", body, &answer)
		default:
			continue
		}
		switch {
		case err == nil && status/100 == 2:
			c.life.setOpen(false)
			c.life.remember(answer.WasReady)
		case err == nil && status == http.StatusConflict && !saying:
			hello = ""
			continue
		// A controller without these routes, or one refusing the claim, will
		// answer the same way every time, and the unit goes on as before.
		case err == nil && status/100 == 4 && status != http.StatusUnauthorized &&
			status != http.StatusRequestTimeout && status != http.StatusTooManyRequests:
			c.life.setOpen(true)
			if status != http.StatusNotFound {
				c.log.Error("control_hello_refused", map[string]any{"status": status})
			}
		default:
			wait = b.next()
			continue
		}
		b.reset()
		hello, sent, sentDegraded = session, phase, degraded
	}
}

// postJSON posts v and reads a successful answer into out, which is left as it
// was if the body says nothing.
func (c *Client) postJSON(ctx context.Context, leaf string, v, out any) (int, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return 0, fmt.Errorf("encode %s: %w", leaf, err)
	}
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(leaf), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 == 2 {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode, nil
}
