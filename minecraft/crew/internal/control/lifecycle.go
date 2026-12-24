package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

// Lifecycle is where the unit has got to in coming into service. The game
// session moves it and the client reports it.
type Lifecycle struct {
	id Identity

	mu    sync.Mutex
	facts *Facts
	ready bool
	// open lifts the standing plan's gate for a controller that will never
	// hear this unit out.
	open bool
}

func NewLifecycle(id Identity) *Lifecycle { return &Lifecycle{id: id} }

// Spawned records that the unit is in the world, its kit not yet checked.
func (l *Lifecycle) Spawned(f Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.facts, l.ready = &f, false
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

// check makes a spawned unit ready once its kit is settled. It stays ready for
// the rest of the session, whatever it uses up afterwards.
func (l *Lifecycle) check(kitted func() bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.facts != nil && !l.ready && kitted() {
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
// kitted says whether the unit holds what it can get of its kit. It must be
// called before Run.
func (c *Client) Report(l *Lifecycle, kitted func() bool) {
	c.life, c.kitted = l, kitted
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
		CrewVersion: f.CrewVersion, Build: f.Build, KitRev: f.KitRev, Phase: phase, Capabilities: f.Capabilities}
	b.Server.Version, b.Server.Protocol = f.ServerVersion, f.Protocol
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
		c.life.check(c.kitted)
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
