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
	busyWait  = chestclaim.LeaseTTL + 15*time.Second
	busyEvery = time.Second
	// Taken off a lease: a take asked for at the last moment still has to be
	// answered, up to fifteen seconds on a loaded server, and then reported.
	leaseMargin  = time.Minute
	declareEvery = 30 * time.Second
)

// Gate is what a skill that works a chest asks. No method blocks: a skill is
// stepped on the tick.
type Gate interface {
	Visit(chest chestclaim.Pos) Visit
	// Keeps reports whether the unit claims some of what it stores of item.
	Keeps(item string) bool
	// Gone reports that there is no chest where one was, which ends every
	// claim on it.
	Gone(chest chestclaim.Pos)
}

// Usage is what a unit saw and did on a visit. Found is the whole contents as
// the chest was found, nil if it was not read.
type Usage struct {
	Found, Taken, Stored map[string]int
}

// Visit is one unit's turn at one chest.
type Visit interface {
	// Poll says where the request stands. floor is how much of each item to
	// leave, when granted, and err why not, when unknown.
	Poll() (state State, floor map[string]int, err error)
	// Lapsed reports a grant too old to take anything more on.
	Lapsed() bool
	// End gives the chest up and says what happened at it. It is safe to call
	// more than once and before an answer.
	End(Usage)
}

// Holder is implemented by an actuator whose unit shares its chests.
type Holder interface{ ChestGate() Gate }

type Logger interface {
	Info(event string, fields map[string]any)
	Error(event string, fields map[string]any)
}

// Client is the Gate that asks crew-control.
type Client struct {
	begin, end, keepAt string
	token              string
	keep               map[string]int
	log                Logger
	http               *http.Client
	now                func() time.Time
	busyWait           time.Duration
	busyEvery          time.Duration

	// stop is closed when the unit is shutting down.
	stop <-chan struct{}

	mu sync.Mutex
	// ended holds, for each chest with a report still being sent, what is
	// closed when it is done with. The next visit to that chest waits for it,
	// or its new lease would have the report refused.
	ended map[chestclaim.Pos]chan struct{}
	// asked is the same for a request for a turn still unanswered: arriving
	// after the next one, it would take the chest back from it.
	asked map[chestclaim.Pos]chan struct{}
	// live is every visit not yet ended that a death or a lost session gives
	// up instead of leaving the next visit to wait it out.
	live map[*visit]struct{}
}

var _ Gate = (*Client)(nil)

// New returns a client for unit, which claims up to keep[item] of what it
// stores in each chest.
func New(base *url.URL, unit, token string, keep map[string]int, log Logger) *Client {
	at := func(leaf string) string { return base.JoinPath("v1", "units", unit, "chest", leaf).String() }
	// An empty list is a statement, that nothing is kept, and null is not.
	if keep == nil {
		keep = map[string]int{}
	}
	return &Client{begin: at("begin"), end: at("end"), keepAt: at("keep"), token: token, keep: keep, log: log,
		http: &http.Client{}, now: time.Now, busyWait: busyWait, busyEvery: busyEvery, ended: map[chestclaim.Pos]chan struct{}{}, asked: map[chestclaim.Pos]chan struct{}{}, live: map[*visit]struct{}{}}
}

func (c *Client) Keeps(item string) bool { return c.keep[item] > 0 }

// Until has reports stop being retried once ctx ends. It is set before the
// first visit.
func (c *Client) Until(ctx context.Context) { c.stop = ctx.Done() }

// after is what a visit to chest waits for.
func (c *Client) after(chest chestclaim.Pos) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if done, ok := c.ended[chest]; ok {
		return done
	}
	done := make(chan struct{})
	close(done)
	return done
}

// Declare tells the controller what the unit now keeps, trying until it is
// heard or ctx ends.
func (c *Client) Declare(ctx context.Context) {
	for {
		_, res, err := c.post(c.keepAt, chestclaim.KeepRequest{Keep: c.keep})
		if err == nil && (res.status == http.StatusOK || res.noRoute()) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(declareEvery):
		}
	}
}

func (c *Client) Gone(chest chestclaim.Pos) {
	// Kept out of live: a chest stays gone whatever becomes of the unit.
	v := c.visit(chest, false)
	go func() {
		for {
			if state, _, _ := v.Poll(); state != Pending {
				break
			}
			time.Sleep(c.busyEvery / 10)
		}
		v.End(Usage{Found: map[string]int{}})
	}()
}

type visit struct {
	c     *Client
	chest chestclaim.Pos

	mu    sync.Mutex
	state State
	floor map[string]int
	id    string
	err   error
	// expires is when nothing more may be taken, and ends when the lease does.
	expires, ends time.Time
	over          bool
}

func (c *Client) Visit(chest chestclaim.Pos) Visit { return c.visit(chest, true) }

// visit starts asking for a turn, which Abandon gives up if abandonable.
func (c *Client) visit(chest chestclaim.Pos, abandonable bool) *visit {
	v := &visit{c: c, chest: chest}
	done := make(chan struct{})
	c.mu.Lock()
	if abandonable {
		c.live[v] = struct{}{}
	}
	before := c.asked[chest]
	c.asked[chest] = done
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			if c.asked[chest] == done {
				delete(c.asked, chest)
			}
			c.mu.Unlock()
			close(done)
		}()
		v.ask(before)
	}()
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

func (v *visit) usage(u Usage) chestclaim.Report {
	return chestclaim.Report{Visit: v.id, Found: u.Found, Taken: u.Taken, Stored: u.Stored, Keep: v.c.keep}
}

func (v *visit) End(u Usage) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.over {
		return
	}
	v.over = true
	v.c.mu.Lock()
	delete(v.c.live, v)
	v.c.mu.Unlock()
	// An unanswered request is released by ask when its answer comes.
	if v.state == Granted {
		v.c.report(v.chest, v.usage(u), v.ends)
	}
}

// Abandon ends every visit still open, as after a death or a lost session.
// The next visit then waits only for a report already on its way, not for
// each dropped request to run out its busy wait.
func (c *Client) Abandon() {
	c.mu.Lock()
	live := make([]*visit, 0, len(c.live))
	for v := range c.live {
		live = append(live, v)
	}
	c.mu.Unlock()
	for _, v := range live {
		v.End(Usage{})
	}
}

// ask waits for the request before this one, if any, and for any report on the
// chest, which that request may have been answered with.
func (v *visit) ask(before <-chan struct{}) {
	c := v.c
	if before != nil {
		select {
		case <-before:
		case <-c.stop:
			return
		}
	}
	select {
	case <-c.after(v.chest):
	case <-c.stop:
		return
	}
	deadline := c.now().Add(c.busyWait)
	for {
		v.mu.Lock()
		over := v.over
		v.mu.Unlock()
		if over {
			return
		}
		asked := c.now()
		out, res, err := c.post(c.begin, chestclaim.BeginRequest{Chest: &v.chest})
		state, why := Unknown, error(nil)
		switch {
		case err != nil:
			why = err
		// A crew-control from before shared chests has no such route.
		case res.noRoute():
			state = Off
		case res.status != http.StatusOK:
			why = fmt.Errorf("status %d", res.status)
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
		case out.TTLSeconds <= 0 || out.Visit == "":
			why = errors.New("unreadable answer")
		default:
			state = Granted
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.state, v.floor, v.id = state, out.Floor, out.Visit
		v.ends = asked.Add(time.Duration(out.TTLSeconds) * time.Second)
		v.expires = v.ends.Add(-leaseMargin)
		if why != nil {
			v.err = fmt.Errorf("%w: %v", ErrUnknown, why)
			c.log.Error("chest_claims_unreadable", map[string]any{"error": why.Error()})
		}
		if v.over && state == Granted {
			c.report(v.chest, v.usage(Usage{}), v.ends)
		}
		return
	}
}

// report sends what a visit did, beside whatever the unit does next. It is
// retried until the lease ends, which outlasts a controller being replaced; a
// repeat of one already applied changes nothing.
func (c *Client) report(chest chestclaim.Pos, d chestclaim.Report, until time.Time) {
	c.mu.Lock()
	before, waiting := c.ended[chest]
	done := make(chan struct{})
	c.ended[chest] = done
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			if c.ended[chest] == done {
				delete(c.ended, chest)
			}
			c.mu.Unlock()
			close(done)
		}()
		if waiting {
			<-before
		}
		if err := c.send(chestclaim.EndRequest{Chest: &chest, Report: d}, until); err != nil {
			// What was stored goes unprotected, and the lease lapses by itself.
			c.log.Error("chest_claim_lost", map[string]any{"error": err.Error()})
		}
	}()
}

func (c *Client) send(body chestclaim.EndRequest, until time.Time) error {
	for {
		_, res, err := c.post(c.end, body)
		if err == nil {
			if res.status == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("status %d", res.status)
			if res.refused() {
				return err
			}
		}
		if !c.now().Add(c.busyEvery).Before(until) {
			return err
		}
		select {
		case <-c.stop:
			return err
		case <-time.After(c.busyEvery):
		}
	}
}

type reply struct {
	status int
	marked bool
}

// noRoute reports a controller that has no chest routes, as against one that
// has them and does not know the unit.
func (a reply) noRoute() bool { return a.status == http.StatusNotFound && !a.marked }

// refused reports an answer that asking again will not change.
func (a reply) refused() bool {
	return a.status >= 400 && a.status < 500 &&
		a.status != http.StatusRequestTimeout && a.status != http.StatusTooManyRequests
}

func (c *Client) post(to string, body any) (chestclaim.BeginResponse, reply, error) {
	var out chestclaim.BeginResponse
	raw, err := json.Marshal(body)
	if err != nil {
		return out, reply{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(raw))
	if err != nil {
		return out, reply{}, err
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
		return out, reply{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		err = json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&out)
	}
	return out, reply{res.StatusCode, res.Header.Get(chestclaim.RouteHeader) != ""}, err
}
