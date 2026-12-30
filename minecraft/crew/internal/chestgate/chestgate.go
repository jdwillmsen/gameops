// Package chestgate asks crew-control how much of a chest a unit must leave
// to the others, and tells it what the unit then took and stored.
package chestgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

type State int

const (
	// Pending: crew-control has not answered, or another unit has the chest.
	Pending State = iota
	Granted
	// Off: nothing protects anything, so the chest is worked as ever.
	Off
	// Unknown: what is protected cannot be read, so nothing may be taken.
	Unknown
)

// ErrUnknown is why a visit that could not learn what is protected failed.
var ErrUnknown = errors.New("cannot tell what is protected in the chest")

const (
	requestTimeout = 5 * time.Second
	// Longer than a lease, so that a unit waits out one that was abandoned.
	busyWait  = 45 * time.Second
	busyEvery = time.Second
	// Taken off a lease, for the answer's journey and the take's.
	leaseMargin = 5 * time.Second
	endTries    = 3
)

// Gate is what a skill that works a chest asks. No method blocks: a skill is
// stepped on the tick.
type Gate interface {
	Visit(chest chestclaim.Pos) Visit
	// Keeps reports whether the unit claims some of what it stores of item.
	Keeps(item string) bool
}

// Visit is one unit's turn at one chest.
type Visit interface {
	// Poll says where the request stands. floor is how much of each item to
	// leave, when granted, and err why not, when unknown.
	Poll() (state State, floor map[string]int, err error)
	// Lapsed reports a grant too old to take anything more on.
	Lapsed() bool
	// End gives the chest up, with what was taken and stored. It is safe to
	// call more than once and before an answer.
	End(taken, stored map[string]int)
}

// Holder is implemented by an actuator whose unit shares its chests.
type Holder interface{ ChestGate() Gate }

type Logger interface {
	Info(event string, fields map[string]any)
	Error(event string, fields map[string]any)
}

// Client is the Gate that asks crew-control.
type Client struct {
	begin, end string
	token      string
	keep       map[string]int
	log        Logger
	http       *http.Client
	now        func() time.Time
	busyWait   time.Duration
	busyEvery  time.Duration

	mu sync.Mutex
	// ended is closed once the last report has been sent. The next visit
	// waits for it, or a late report would give up the lease it had just got.
	ended chan struct{}
}

var _ Gate = (*Client)(nil)

// New returns a client for unit, which claims up to keep[item] of what it
// stores in each chest.
func New(base *url.URL, unit, token string, keep map[string]int, log Logger) *Client {
	at := func(leaf string) string { return base.JoinPath("v1", "units", unit, "chest", leaf).String() }
	done := make(chan struct{})
	close(done)
	return &Client{begin: at("begin"), end: at("end"), token: token, keep: keep, log: log,
		http: &http.Client{}, now: time.Now, busyWait: busyWait, busyEvery: busyEvery, ended: done}
}

func (c *Client) Keeps(item string) bool { return c.keep[item] > 0 }

type visit struct {
	c     *Client
	chest chestclaim.Pos

	mu      sync.Mutex
	state   State
	floor   map[string]int
	err     error
	expires time.Time
	over    bool
}

func (c *Client) Visit(chest chestclaim.Pos) Visit {
	c.mu.Lock()
	before := c.ended
	c.mu.Unlock()
	v := &visit{c: c, chest: chest}
	go v.ask(before)
	return v
}

func (v *visit) Poll() (State, map[string]int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state, v.floor, v.err
}

func (v *visit) Lapsed() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state == Granted && !v.c.now().Before(v.expires)
}

func (v *visit) End(taken, stored map[string]int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.over {
		return
	}
	v.over = true
	// An unanswered request is released by ask when its answer comes.
	if v.state == Granted {
		v.c.report(v.chest, chestclaim.Delta{Taken: taken, Stored: stored, Keep: v.c.keep})
	}
}

func (v *visit) ask(before chan struct{}) {
	<-before
	c := v.c
	deadline := c.now().Add(c.busyWait)
	for {
		v.mu.Lock()
		over := v.over
		v.mu.Unlock()
		if over {
			return
		}
		asked := c.now()
		out, status, err := c.post(c.begin, chestclaim.BeginRequest{Chest: &v.chest})
		state, why := Unknown, error(nil)
		switch {
		case err != nil:
			why = err
		// A crew-control from before shared chests has no such route.
		case status == http.StatusNotFound:
			state = Off
		case status != http.StatusOK:
			why = fmt.Errorf("status %d", status)
		case out.Protection == chestclaim.ProtectionOff:
			state = Off
		case out.Protection != chestclaim.ProtectionOn:
			why = errors.New("unreadable answer")
		case out.Busy:
			if c.now().Before(deadline) {
				time.Sleep(c.busyEvery)
				continue
			}
			why = errors.New("another unit kept the chest")
		case out.TTLSeconds <= 0:
			why = errors.New("unreadable answer")
		default:
			state = Granted
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.state, v.floor = state, out.Floor
		v.expires = asked.Add(time.Duration(out.TTLSeconds)*time.Second - leaseMargin)
		if why != nil {
			v.err = fmt.Errorf("%w: %v", ErrUnknown, why)
			c.log.Error("chest_claims_unreadable", map[string]any{"error": why.Error()})
		}
		if v.over && state == Granted {
			c.report(v.chest, chestclaim.Delta{})
		}
		return
	}
}

// report sends what a visit did, after any report before it.
func (c *Client) report(chest chestclaim.Pos, d chestclaim.Delta) {
	c.mu.Lock()
	before, done := c.ended, make(chan struct{})
	c.ended = done
	c.mu.Unlock()
	go func() {
		defer close(done)
		<-before
		var err error
		for try := range endTries {
			var status int
			_, status, err = c.post(c.end, chestclaim.EndRequest{Chest: &chest, Delta: d})
			if err == nil && status == http.StatusOK {
				return
			}
			if err == nil {
				err = fmt.Errorf("status %d", status)
			}
			if try < endTries-1 {
				time.Sleep(c.busyEvery)
			}
		}
		// What was stored goes unprotected, and the lease lapses by itself.
		c.log.Error("chest_claim_lost", map[string]any{"error": err.Error()})
	}()
}

func (c *Client) post(to string, body any) (chestclaim.BeginResponse, int, error) {
	var out chestclaim.BeginResponse
	raw, err := json.Marshal(body)
	if err != nil {
		return out, 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(raw))
	if err != nil {
		return out, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		// The error spells the URL out, which names the controller.
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return out, 0, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		err = json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&out)
	}
	return out, res.StatusCode, err
}
