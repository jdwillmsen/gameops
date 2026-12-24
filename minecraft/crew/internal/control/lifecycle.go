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

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
)

const (
	phaseJoining = "joining"
	phaseKitting = "kitting"
	phaseReady   = "ready"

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
	// KitFailed says the last visit to the kit ended in an error.
	KitFailed() bool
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
	// open lifts the standing plan's gate for a controller that will never
	// hear this unit out.
	open bool
}

func NewLifecycle(id Identity) *Lifecycle { return &Lifecycle{id: id, now: time.Now} }

// Spawned records that the unit is in the world, its kit not yet checked.
func (l *Lifecycle) Spawned(f Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.facts, l.ready, l.since = &f, false, l.now()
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
	return l.ready || l.open
}

// check makes a spawned unit ready once its kit is settled, or once it has
// been kept from it long enough. It stays ready for the rest of the session,
// whatever it uses up afterwards.
func (l *Lifecycle) check(kit Kit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.facts != nil && !l.ready && (kit.KitSettled() || !kit.KitFailed() && l.now().Sub(l.since) >= kitWait) {
		l.ready = true
	}
}

func (l *Lifecycle) snapshot() (phase string, facts *Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.facts == nil:
		return phaseJoining, nil
	case l.ready:
		return phaseReady, l.facts
	}
	return phaseKitting, l.facts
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

func helloOf(id Identity, session, phase string, f Facts) helloBody {
	b := helloBody{World: id.World, Name: id.Name, Role: id.Role, Squad: id.Squad, SessionID: session,
		CrewVersion: label(f.CrewVersion), Build: label(f.Build), KitRev: label(f.KitRev), Phase: phase, Capabilities: f.Capabilities}
	b.Server.Version, b.Server.Protocol = label(f.ServerVersion), f.Protocol
	b.Player.UniqueID = strconv.FormatInt(f.UniqueID, 10)
	return b
}

// reportLifecycle says hello once a session is in the world and reports each
// phase after. A controller restart loses what it was told, so a reconnect to
// it says hello again.
func (c *Client) reportLifecycle(ctx context.Context) {
	var (
		b           backoff
		wait        = reportEvery
		hello, sent string
	)
	for c.sleep(ctx, wait) {
		wait = reportEvery
		c.life.check(c.kit)
		if c.rehello.Swap(false) {
			hello = ""
		}
		session := sessionid.Current()
		phase, facts := c.life.snapshot()
		if facts == nil || session == "" {
			continue
		}
		var (
			status int
			err    error
		)
		saying := hello != session
		switch {
		case saying:
			status, err = c.postJSON(ctx, "hello", helloOf(c.life.id, session, phase, *facts))
		case sent != phase:
			status, err = c.postJSON(ctx, "phase", map[string]string{"session_id": session, "phase": phase})
		default:
			continue
		}
		switch {
		case err == nil && status/100 == 2:
			c.life.setOpen(false)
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
		hello, sent = session, phase
	}
}

func (c *Client) postJSON(ctx context.Context, leaf string, v any) (int, error) {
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}
