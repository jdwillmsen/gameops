// Package telemetry polls each unit's status and fans the result out to the
// console as a snapshot and a change-driven event stream.
package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/scope"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/dimension"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

const (
	offlineAfter = 2
	// A unit's state is small; the cap keeps a misbehaving upstream from
	// filling memory on a 50m-CPU pod.
	maxBodyBytes = 1 << 20
	phaseParked  = "parked"
)

// Status is what the console shows per unit. Position is left out on purpose:
// the public view carries no coordinates.
type Status struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Role is the unit's claimed job as its own state reported it, one of
	// roles; empty when it has none or reported something else.
	Role string `json:"role,omitempty"`
	// World is the roster's slug for the world the unit plays in, and Dim
	// the closed name of the dimension it stands in; empty while the unit
	// has not said where it is. Both are names from fixed lists, not
	// places, so the public view may carry them.
	World string `json:"world,omitempty"`
	Dim   string `json:"dim,omitempty"`
	// Effects are the unit's status effects by closed name, sorted, so the
	// public tiles never show text a unit chose; empty when it has none.
	Effects []string `json:"effects,omitempty"`
	// UnderAttack is set while several hostile mobs are close, with the
	// event's hysteresis so a mob at the edge of range does not flicker it.
	// Status carries the bit only; the counts are on the unit's own state,
	// which the proxy serves as it is.
	UnderAttack bool `json:"under_attack,omitempty"`
	// DayPhase is dawn, day, dusk or night from the unit's world clock, empty
	// until it has one; Raining is its last rain event. Status is curated
	// and leaves the biome out, but that is not secrecy: the unit's own
	// state, served by the proxy to anyone, carries env.biome.
	DayPhase string `json:"day_phase,omitempty"`
	Raining  bool   `json:"raining,omitempty"`
	Online   bool   `json:"online"`
	// Stopped is the declaration's word that the unit is not running.
	Stopped bool         `json:"stopped,omitempty"`
	Health  *float32     `json:"health"`
	Hunger  *float32     `json:"hunger"`
	Dead    bool         `json:"dead"`
	Task    *TaskSummary `json:"task"`
	Seen    time.Time    `json:"seen"`
	// Lost says enough polls in a row have failed to count the unit offline,
	// which Online alone cannot tell from a unit not asked yet.
	Lost bool `json:"-"`
}

type TaskSummary struct {
	ID       string `json:"id"`
	Template string `json:"template"`
	State    string `json:"state"`
	Item     string `json:"item"`
	Qty      int    `json:"qty"`
	Progress int    `json:"progress"`
	// Waiting says what holds a running task up; empty while it is working.
	Waiting string `json:"waiting,omitempty"`
	// Skill is the step in hand, as closedTask leaves it.
	Skill string `json:"skill,omitempty"`
}

// LiveItem is one non-empty slot of the unit's own inventory, as its state
// reported it.
type LiveItem struct {
	Slot  int    `json:"slot"`
	Name  string `json:"name"`
	Count int    `json:"count"`
	// DurabilityPct is nil for an item with no wear and from a unit that
	// predates the field.
	DurabilityPct *int `json:"durability_pct,omitempty"`
}

// LiveArmour is one worn piece, slot being helmet, chest, legs or boots.
type LiveArmour struct {
	Slot          string `json:"slot"`
	Name          string `json:"name"`
	DurabilityPct *int   `json:"durability_pct,omitempty"`
}

// LiveEffect is one status effect on the unit, as its state reported it.
// Duration is in ticks and negative means it does not expire.
type LiveEffect struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Amplifier int    `json:"amplifier"`
	Duration  int    `json:"duration"`
}

// LiveEnv is the unit's reading of the world around it.
type LiveEnv struct {
	DayPhase string `json:"day_phase,omitempty"`
	Biome    string `json:"biome,omitempty"`
	Raining  bool   `json:"raining"`
}

// Live is what a unit's own /v1/state said at the last poll. It answers the
// operator-only detail view; unlike Status this service never broadcasts it.
// The same body is public through the proxy's /units/{id}/v1/state, so the
// split is curation of this service's surfaces, not a secret.
type Live struct {
	ID     string
	Online bool
	Dead   bool
	// Spawned says the unit is in the world, and SessionID names its current
	// connection; both are its own words.
	Spawned   bool
	SessionID string
	// PlanDue is the unit's word that its standing plan has work to do now,
	// false from one that reports no plan. DoneAt is when a newly finished
	// task was last seen in its list.
	PlanDue bool
	DoneAt  time.Time
	// Health and Hunger are nil until the unit reported them.
	Health, Hunger *float32
	Inventory      []LiveItem
	Armour         []LiveArmour
	// Offhand is nil when empty. InventoryUnknown says the server has not
	// sent the inventory, so an empty one means nothing.
	Offhand          *LiveItem
	InventoryUnknown bool
	// GridHeld is the unit saying a craft left something in a grid, which its
	// inventory does not list. GridSaid is false from a unit that cannot say,
	// which an older build never does.
	GridHeld bool
	GridSaid bool
	// Env carries the biome, which Status leaves out.
	Env     LiveEnv
	Effects []LiveEffect
	// PlayerID is the id the unit reports for its player, which is the one
	// its record in the world save is filed under; empty until it has one.
	PlayerID string
	// At is when the poll that filled this succeeded.
	At time.Time
}

// roles is the closed set a unit may report. The state body is the unit's own
// word, and Status goes to every viewer of the public console, so anything
// outside the set is dropped rather than shown.
var roles = map[string]bool{"vanguard": true, "striker": true, "ranger": true, "mender": true, "builder": true}

var errParked = errors.New("unit is parked")

// Only the fields the summary needs; crew's own types are internal to crew.
type stateResponse struct {
	// Version is the crew build, SessionID the unit's current connection to
	// the game server; an older unit sends no session.
	Version   string `json:"version"`
	SessionID string `json:"session_id"`
	// Phase is "parked" from a unit that was told to leave.
	Phase string `json:"phase"`
	Unit  struct {
		Role string `json:"role"`
	} `json:"unit"`
	// Plan is absent from a unit with no standing plan, or built before it
	// said so.
	Plan *struct {
		Due bool `json:"due"`
	} `json:"plan"`
	State struct {
		Spawned     bool    `json:"spawned"`
		Dead        bool    `json:"dead"`
		Health      float32 `json:"health"`
		HealthKnown bool    `json:"health_known"`
		Hunger      float32 `json:"hunger"`
		HungerKnown bool    `json:"hunger_known"`

		Position      [3]float32 `json:"position"`
		PositionKnown bool       `json:"position_known"`
		Yaw           float32    `json:"yaw"`
		Dimension     int32      `json:"dimension"`

		HeldSlot  int          `json:"held_slot"`
		HeldKnown bool         `json:"held_known"`
		Inventory []LiveItem   `json:"inventory"`
		Armour    []LiveArmour `json:"armour"`
		Offhand   *LiveItem    `json:"offhand"`
		// From a unit that predates it, false.
		InventoryUnknown bool         `json:"inventory_unknown"`
		GridHeld         *bool        `json:"grid_held"`
		Effects          []LiveEffect `json:"effects"`
		Env              LiveEnv      `json:"env"`
		UniqueID         string       `json:"unique_id"`
	} `json:"state"`
	Threat *struct {
		Hostiles int `json:"hostiles"`
		Players  int `json:"players"`
	} `json:"threat"`
	// Movement is absent from a unit that predates the count.
	Movement *struct {
		Corrections *uint64 `json:"corrections"`
	} `json:"movement"`
	Tasks struct {
		Current *TaskSummary `json:"current"`
		Recent  []recentTask `json:"recent"`
		Fight   *fightWire   `json:"fight"`
	} `json:"tasks"`
}

type Poller struct {
	// Scope narrows what a stream carries; set before serving.
	Scope scope.Func

	roster roster.View
	// units and every per-unit slice beside it are replaced together, under
	// mu and only by the poll loop.
	units   []roster.Unit
	client  *http.Client
	every   time.Duration
	timeout time.Duration
	// Interval of the full-snapshot refresh on an otherwise quiet stream.
	keepalive time.Duration

	mu       sync.Mutex
	statuses []Status
	// shared is the copy of statuses every reader of one poll is handed;
	// nil once a poll has moved them on.
	shared   []Status
	failures []int
	subs     map[chan []Status]struct{}
	streams  int
	workSrc  WorkSource
	wsubs    map[*workSub]struct{}
	// Per-unit shared bytes of the work feed; see feedCache for why.
	workCaches map[string]*feedCache

	tracks    []track
	feed      []Event
	seq       uint64
	esubs     map[chan Event]struct{}
	positions []Position
	// born is the events of the tick in progress, until OnEvents takes them.
	born []Born
	// OnEvents, when set, receives the events born in one tick with each
	// unit's position at that moment, after the tick's state is published.
	// It runs on the poll loop, so it must not block.
	OnEvents func([]Born)
	// OnPoll, when set, receives every unit's state once per tick, after the
	// tick's events. Like OnEvents it runs on the poll loop and must not block.
	OnPoll  func(time.Time, []UnitState)
	lives   []Live
	jobsSrc JobsSource
	// Shared bytes of the jobs feed; see feedCache for why.
	jobsCache feedCache
	jsubs     map[chan struct{}]struct{}
}

func NewPoller(r roster.View, client *http.Client, every time.Duration) *Poller {
	units := r.Units()
	p := &Poller{
		roster:     r,
		units:      units,
		client:     client,
		every:      every,
		timeout:    every * 8 / 10,
		keepalive:  defaultKeepalive,
		statuses:   make([]Status, len(units)),
		failures:   make([]int, len(units)),
		subs:       map[chan []Status]struct{}{},
		wsubs:      map[*workSub]struct{}{},
		tracks:     make([]track, len(units)),
		esubs:      map[chan Event]struct{}{},
		positions:  make([]Position, len(units)),
		lives:      make([]Live, len(units)),
		jsubs:      map[chan struct{}]struct{}{},
		workCaches: map[string]*feedCache{},
	}
	for i, u := range units {
		p.positions[i] = Position{ID: u.ID, World: u.World}
		p.statuses[i] = Status{ID: u.ID, Name: u.Name, World: u.World, Stopped: u.Stopped}
		p.lives[i] = Live{ID: u.ID}
		p.workCaches[u.ID] = &feedCache{}
	}
	return p
}

// Run polls until ctx ends. Each tick waits for its polls, and every poll is
// bounded by the request timeout, so ticks never pile up.
func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(p.every)
	defer t.Stop()
	for {
		p.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type result struct {
	at  time.Time
	st  stateResponse
	err error
}

// sameUnit ignores what a change of declaration can alter without changing
// anything the poller holds or shows.
func sameUnit(a, b roster.Unit) bool {
	return a.ID == b.ID && a.Name == b.Name && a.World == b.World && a.URL.String() == b.URL.String() && a.Stopped == b.Stopped
}

// reconcile follows the roster: units it added start fresh, units it removed
// are forgotten, and every unit it kept carries its state across.
func (p *Poller) reconcile() {
	units := p.roster.Units()
	if slices.EqualFunc(units, p.units, sameUnit) {
		return
	}
	p.mu.Lock()
	old := make(map[string]int, len(p.units))
	for i, u := range p.units {
		old[u.ID] = i
	}
	statuses := make([]Status, len(units))
	failures := make([]int, len(units))
	tracks := make([]track, len(units))
	positions := make([]Position, len(units))
	lives := make([]Live, len(units))
	caches := make(map[string]*feedCache, len(units))
	var added []string
	for i, u := range units {
		j, known := old[u.ID]
		// A unit stopped or started again carries nothing across: what it
		// held was read from a process that is gone.
		if known && p.units[j].World == u.World && p.units[j].Stopped == u.Stopped {
			statuses[i], failures[i], tracks[i] = p.statuses[j], p.failures[j], p.tracks[j]
			positions[i], lives[i], caches[u.ID] = p.positions[j], p.lives[j], p.workCaches[u.ID]
			statuses[i].Name = u.Name
			continue
		}
		statuses[i] = Status{ID: u.ID, Name: u.Name, World: u.World, Stopped: u.Stopped}
		positions[i] = Position{ID: u.ID, World: u.World}
		lives[i] = Live{ID: u.ID}
		caches[u.ID] = &feedCache{}
		added = append(added, u.ID)
	}
	p.units, p.statuses, p.failures, p.tracks = units, statuses, failures, tracks
	p.positions, p.lives, p.workCaches = positions, lives, caches
	p.shared = nil
	p.publishLocked()
	p.mu.Unlock()
	// Open streams hold no work history for a unit they have not seen.
	for _, id := range added {
		p.PublishWork(id)
	}
}

// unitIDs is the units being polled, for readers outside the poll loop.
func (p *Poller) unitIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, len(p.units))
	for i, u := range p.units {
		ids[i] = u.ID
	}
	return ids
}

func (p *Poller) tick(ctx context.Context) {
	p.reconcile()
	results := make([]result, len(p.units))
	var wg sync.WaitGroup
	for i := range p.units {
		if p.units[i].Stopped {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Stamped before asking, so that a slow neighbour cannot make this
			// answer look newer than it is.
			results[i].at = time.Now()
			results[i].st, results[i].err = p.fetch(ctx, p.units[i])
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	now := time.Now()

	p.mu.Lock()
	changed := false
	for i, res := range results {
		if p.units[i].Stopped {
			continue
		}
		next := p.statuses[i]
		if res.err == nil {
			p.failures[i] = 0
			next.Online, next.Lost = true, false
			next.Seen = now
			next.Role = ""
			if roles[res.st.Unit.Role] {
				next.Role = res.st.Unit.Role
			}
			next.Dead = res.st.State.Dead
			next.Effects = closedEffects(res.st.State.Effects)
			env := closedEnv(res.st.State.Env)
			next.DayPhase, next.Raining = env.DayPhase, env.Raining
			next.Health = nil
			if res.st.State.HealthKnown {
				h := res.st.State.Health
				next.Health = &h
			}
			next.Hunger = nil
			if res.st.State.HungerKnown {
				h := res.st.State.Hunger
				next.Hunger = &h
			}
			next.Task = closedTask(res.st.Tasks.Current)
			s := res.st.State
			p.positions[i] = Position{ID: p.units[i].ID, World: p.units[i].World, X: s.Position[0], Y: s.Position[1], Z: s.Position[2], Yaw: s.Yaw, Dim: s.Dimension, Known: s.PositionKnown}
			next.Dim = ""
			if s.PositionKnown {
				p.positions[i].DimName = dimension.Name(s.Dimension)
				next.Dim = p.positions[i].DimName
			}

			t := &p.tracks[i]
			for _, done := range res.st.Tasks.Recent {
				if done.State == "done" && done.Updated.After(t.doneStamp) {
					t.doneStamp, t.doneAt = done.Updated, now
				}
			}
			p.lives[i] = Live{
				PlanDue: s.Spawned && res.st.Plan != nil && res.st.Plan.Due, DoneAt: t.doneAt,
				ID: p.units[i].ID, Online: true, Dead: s.Dead, At: res.at,
				Spawned: s.Spawned, SessionID: res.st.SessionID,
				Health: next.Health, Hunger: next.Hunger,
				Inventory: s.Inventory, Armour: s.Armour, Offhand: s.Offhand, InventoryUnknown: s.InventoryUnknown, GridHeld: s.GridHeld != nil && *s.GridHeld, GridSaid: s.GridHeld != nil, Effects: s.Effects, Env: env, PlayerID: s.UniqueID,
			}
		} else {
			p.failures[i]++
			if p.failures[i] >= offlineAfter {
				// Stale health or task on an offline unit would read as live.
				next.Lost = true
				next.Online, next.Health, next.Hunger, next.Task, next.Dead, next.Effects = false, nil, nil, nil, false, nil
				next.DayPhase, next.Raining, next.UnderAttack, next.Dim = "", false, false, ""
				p.positions[i] = Position{ID: p.units[i].ID, World: p.units[i].World}
				p.lives[i] = Live{ID: p.units[i].ID}
			}
		}
		// A single failed poll leaves the unit online, so it is not an event.
		if res.err == nil || !next.Online {
			p.observeLocked(i, next, res, now)
			next.UnderAttack = next.Online && p.tracks[i].underAttack
		}
		if !sameShown(p.statuses[i], next) {
			changed = true
		}
		p.statuses[i] = next
	}
	p.shared = nil
	if changed {
		p.publishLocked()
	}
	// History is handed over off the lock: the sink may take longer than a
	// poll is allowed to.
	born := p.born
	p.born = nil
	states := p.statesLocked()
	p.mu.Unlock()
	if p.OnEvents != nil && len(born) > 0 {
		p.OnEvents(born)
	}
	if p.OnPoll != nil {
		p.OnPoll(now, states)
	}
}

// Seen moves every tick, so it is left out of the comparison or every poll
// would count as a change.
func sameShown(a, b Status) bool {
	if a.Online != b.Online || a.Dead != b.Dead || a.Role != b.Role || a.Dim != b.Dim || a.UnderAttack != b.UnderAttack || a.DayPhase != b.DayPhase || a.Raining != b.Raining || !slices.Equal(a.Effects, b.Effects) {
		return false
	}
	if (a.Hunger == nil) != (b.Hunger == nil) || (a.Hunger != nil && *a.Hunger != *b.Hunger) {
		return false
	}
	if (a.Health == nil) != (b.Health == nil) || (a.Health != nil && *a.Health != *b.Health) {
		return false
	}
	if (a.Task == nil) != (b.Task == nil) || (a.Task != nil && *a.Task != *b.Task) {
		return false
	}
	return true
}

func (p *Poller) fetch(ctx context.Context, u roster.Unit) (stateResponse, error) {
	var out stateResponse
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL.JoinPath("v1/state").String(), nil)
	if err != nil {
		return out, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		return out, fmt.Errorf("status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&out); err != nil {
		return out, err
	}
	// A parked unit answers so that it can be ready to its orchestrator, which
	// must not read here as a unit back in service.
	if out.Phase == phaseParked && !out.State.Spawned {
		return out, errParked
	}
	return out, nil
}

// Snapshot returns the statuses in roster order. Callers share one slice and
// must not write to its elements.
func (p *Poller) Snapshot() []Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshotLocked()
}

// Live returns the unit's own state as its last successful poll read it.
// It is for the operator-only views: unlike Snapshot it carries what the
// unit holds, so it is never fanned out to the public stream.
func (p *Poller) Live(id string) (Live, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, u := range p.units {
		if u.ID == id {
			return p.lives[i], true
		}
	}
	return Live{}, false
}

func (p *Poller) snapshotLocked() []Status {
	if p.shared == nil {
		copied := append([]Status(nil), p.statuses...)
		// Capped, so a caller's append copies instead of writing into it.
		p.shared = copied[:len(copied):len(copied)]
	}
	return p.shared
}

// Subscribe delivers a snapshot whenever something shown changed. The buffer
// holds one value and a slow reader loses stale ones: only the latest matters.
func (p *Poller) Subscribe() (<-chan []Status, func()) {
	ch := make(chan []Status, 1)
	p.mu.Lock()
	p.subs[ch] = struct{}{}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		delete(p.subs, ch)
		p.mu.Unlock()
	}
}

func (p *Poller) publishLocked() {
	snap := p.snapshotLocked()
	for ch := range p.subs {
		select {
		case <-ch:
		default:
		}
		// Sends happen only under p.mu, so the slot just freed stays free.
		ch <- snap
	}
}

func (p *Poller) observeLocked(i int, st Status, res result, now time.Time) {
	o := observation{online: st.Online, dead: st.Dead, health: st.Health, hunger: st.Hunger}
	if c := st.Task; c != nil {
		o.curID, o.curTemplate, o.curProgress = c.ID, c.Template, c.Progress
	}
	if pos := p.positions[i]; pos.Known {
		o.pos, o.posKnown = [3]float32{pos.X, pos.Y, pos.Z}, true
	}
	o.recent = res.st.Tasks.Recent
	o.effects = res.st.State.Effects
	o.fight = res.st.Tasks.Fight.totals()
	if m := res.st.Movement; m != nil {
		o.corrections = m.Corrections
	}
	o.dayPhase = closedEnv(res.st.State.Env).DayPhase
	if t := res.st.Threat; t != nil {
		o.threat = &Threat{Hostiles: min(max(t.Hostiles, 0), maxThreatCount), Players: min(max(t.Players, 0), maxThreatCount)}
	}
	o.wear, o.wearItem = wearOf(res.st.State.HeldSlot, res.st.State.HeldKnown, res.st.State.Inventory, res.st.State.Armour)
	for _, e := range p.tracks[i].observe(o, now) {
		p.born = append(p.born, Born{Event: p.appendEventLocked(i, e), Pos: p.positions[i],
			Session: res.st.SessionID, Version: res.st.Version})
	}
}
