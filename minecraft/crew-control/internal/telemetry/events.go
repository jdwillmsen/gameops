package telemetry

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	feedSize = 200
	// recentListSize is how many tasks a unit's recent list holds.
	recentListSize = 5
	// A running task whose progress has not moved for this long is reported
	// once as stuck. Gather and haul steps normally advance within seconds.
	stuckAfter = 90 * time.Second
	// Walking this far counts as progress, so long walks are not stuck.
	movedBlocks = 3
	lowHealth   = 6
	lowHunger   = 6
)

// Event is one line of the fleet log. It carries no coordinates, so the
// public console may show it.
type Event struct {
	Seq  uint64    `json:"seq"`
	At   time.Time `json:"at"`
	Unit string    `json:"unit"`
	Name string    `json:"name"`
	// Kind is one of online, offline, died, respawned, task_started,
	// task_done, task_failed, task_cancelled, task_ended (outcome unknown),
	// tasks_missed, stuck, low_health, low_hunger, tool_worn, effect_gained, effect_lost, threat_high, fight_ended, rubberbanding.
	Kind string `json:"kind"`
	// Level is ok, info, warn or crit; the console colours and toasts by it.
	Level string `json:"level"`
	Text  string `json:"text"`
	// World and Dim say where the unit was: the roster's world slug, and the
	// closed dimension name at the poll that produced the event, empty when
	// the unit's position was not known. Names, not coordinates.
	World string `json:"world,omitempty"`
	Dim   string `json:"dim,omitempty"`
	// Task is the work item a task event is about, when there is one. It is
	// the queue's id, which the history store keys on; the text alone cannot
	// carry it.
	Task string `json:"task,omitempty"`
	// DayPhase is the unit's closed day phase at the poll that raised the
	// event, empty when it had no clock. Day phase is public, so it rides the
	// feed: the dashboard charts deaths by it and the replay shades by it.
	DayPhase string `json:"day_phase,omitempty"`
	// Template is the task template a task event is about. The public feed
	// carries it because its text already names it and the console groups
	// by it; a reader maps it through its own closed list. Took is how long
	// the unit's own record says the task ran, zero when it is not known,
	// and is for the history store only.
	Template string        `json:"template,omitempty"`
	Took     time.Duration `json:"-"`
	// Reason is the unit's own words for a failed task, untouched. Text carries
	// it too, but trimmed and behind a prefix; the fleet metrics classify this.
	Reason string `json:"-"`
	// ReasonCode is the unit's closed code for Reason, empty from a unit that
	// predates it. History keys on it; the public feed does not show it.
	ReasonCode string `json:"-"`
	// Attrs are closed-vocabulary details of an event for the history store's
	// payload only, such as the slot and bucket of tool_worn. Every value is
	// from a fixed list or a bounded number, never the unit's free text.
	Attrs map[string]any `json:"-"`
}

// Position is where a unit stands. It is only ever sent to signed-in streams.
type Position struct {
	ID    string  `json:"id"`
	X     float32 `json:"x"`
	Y     float32 `json:"y"`
	Z     float32 `json:"z"`
	Yaw   float32 `json:"yaw"`
	Dim   int32   `json:"dim"`
	Known bool    `json:"known"`
	// World is the unit's roster world, and DimName the closed name of Dim,
	// empty until the position is known; Dim stays the unit's raw id.
	World   string `json:"world,omitempty"`
	DimName string `json:"dim_name,omitempty"`
}

// track is what the poller remembers about a unit between polls to tell what
// changed. The zero value has seen nothing, so the first poll sets a baseline
// instead of announcing every unit as newly online.
type track struct {
	// doneStamp is the unit's own time on the newest finished task in its
	// list, and doneAt when this service saw it: the two clocks may differ.
	doneStamp, doneAt time.Time
	seeded            bool
	online            bool
	dead              bool
	lowHP             bool
	lowFood           bool
	taskID            string
	template          string
	progress          int
	progressAt        time.Time
	// anchor is where the unit stood when progressAt last moved.
	anchor      [3]float32
	anchorKnown bool
	stuck       bool
	// tasks remembers the ids seen lately: the recent list is short, so one
	// that drops off it can come back and must not be counted again. It is
	// not reset when a unit goes offline, for the same reason.
	tasks taskMemory
	// recentSeeded is false until the first online poll, which only records
	// what had already finished.
	recentSeeded bool
	// wear is, per watched slot, the bucket of each worn item seen there,
	// see bucketOf; fine items are absent.
	wear [len(wearSlots)]map[string]int
	// wearSeeded is false until the first reading of a session, which only
	// sets the baseline in wear.
	wearSeeded bool
	// effects are the unit's status effects at the last poll, by id.
	effects       map[int]heldEffect
	effectsSeeded bool
	// underAttack is the threat_high state, with its hysteresis.
	underAttack bool
	// fightPrev is the fight totals at the last poll, nil before the first
	// and while the unit reports none; fight is the one under way, if any.
	fightPrev *FightTotals
	fight     *openFight
	// held is the durability left on the held item at the last poll, nil
	// when unknown, and heldItem is its name; the gauge and the
	// tool_breaking alert read them.
	held     *int
	heldItem string
	// corrections is the unit's running correction count at the last poll,
	// nil before the first and from a unit that does not report it; the
	// window holds the growth in the last rubberbandWindow.
	corrections      *uint64
	correctionWindow []correctionSample
	rubberbanding    bool
	rubberbandSaid   time.Time
}

type recentTask struct {
	ID       string `json:"id"`
	Template string `json:"template"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	// ReasonCode is absent from an older unit's list.
	ReasonCode string    `json:"reason_code"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
}

// took is how long a finished task ran: its last update is the moment it
// reached its final state. Zero when the unit sent no usable times.
func (r recentTask) took() time.Duration {
	if r.Created.IsZero() || r.Updated.Before(r.Created) {
		return 0
	}
	return r.Updated.Sub(r.Created)
}

type observation struct {
	online      bool
	dead        bool
	health      *float32
	hunger      *float32
	curID       string
	curTemplate string
	curProgress int
	pos         [3]float32
	posKnown    bool
	recent      []recentTask
	wear        [len(wearSlots)]*int
	wearItem    [len(wearSlots)]string
	effects     []LiveEffect
	// threat is nil from a unit that predates the field or does not yet know
	// where it is, which is not the same as nothing nearby.
	threat *Threat
	// fight is the warrior's running totals, nil when it reports none.
	fight *FightTotals
	// dayPhase is the closed phase at this poll, empty when unknown.
	dayPhase string
	// corrections is the unit's running count of server movement corrections,
	// nil from a unit that predates the field.
	corrections *uint64
}

// observe advances t to o and returns what changed, each event stamped with
// the phase of day it happened in. It is pure so the rules are testable
// without a poller.
func (t *track) observe(o observation, now time.Time) []Event {
	out := t.advance(o, now)
	for i := range out {
		out[i].DayPhase = o.dayPhase
	}
	return out
}

func (t *track) advance(o observation, now time.Time) []Event {
	var out []Event
	add := func(kind, level, text string) {
		out = append(out, Event{At: now, Kind: kind, Level: level, Text: text})
	}
	addTask := func(kind, level, text, task, template string) {
		out = append(out, Event{At: now, Kind: kind, Level: level, Text: text, Task: task, Template: template})
	}
	defer func() {
		t.seeded = true
		t.online, t.dead = o.online, o.dead
		t.held, t.heldItem = nil, ""
		if o.online {
			t.held, t.heldItem = o.wear[heldWear], o.wearItem[heldWear]
		}
	}()
	if !t.seeded {
		t.baselineWear(o.wear, o.wearItem)
		t.observeEffects(o.effects, now)
		t.underAttack = o.threat != nil && o.threat.Hostiles >= threatHigh
		t.fightPrev = o.fight
		t.corrections = o.corrections
		t.taskID, t.template, t.progress, t.progressAt = o.curID, o.curTemplate, o.curProgress, now
		t.anchor, t.anchorKnown = o.pos, o.posKnown
		t.lowHP = o.health != nil && *o.health <= lowHealth
		t.lowFood = o.hunger != nil && *o.hunger <= lowHunger
		if o.online {
			t.finishedSince(o.recent, "", now)
			if o.curID != "" {
				t.tasks.add(o.curID, false)
			}
		}
		return nil
	}
	if t.online != o.online {
		if o.online {
			add("online", "ok", "connected")
		} else {
			add("offline", "crit", "went offline")
			t.taskID, t.template, t.stuck, t.lowHP, t.lowFood = "", "", false, false, false
			t.wear, t.wearSeeded = [len(wearSlots)]map[string]int{}, false
			t.effects, t.effectsSeeded = nil, false
			t.underAttack = false
			t.resetCorrections()
			out = append(out, t.observeFight(nil, now)...)
			return out
		}
	}
	if !o.online {
		return out
	}
	switch {
	case !t.dead && o.dead:
		add("died", "crit", "died")
	case t.dead && !o.dead:
		add("respawned", "info", "respawned")
	}

	low := o.health != nil && *o.health <= lowHealth && !o.dead
	if low && !t.lowHP {
		add("low_health", "warn", fmt.Sprintf("health low (%d)", int(*o.health)))
	}
	t.lowHP = low
	hungry := o.hunger != nil && *o.hunger <= lowHunger
	if hungry && !t.lowFood {
		add("low_hunger", "warn", fmt.Sprintf("hunger low (%d)", int(*o.hunger)))
	}
	t.lowFood = hungry
	out = append(out, t.observeWear(o.wear, o.wearItem, now)...)
	out = append(out, t.observeEffects(o.effects, now)...)
	out = append(out, t.observeThreat(o.threat, now)...)
	out = append(out, t.observeFight(o.fight, now)...)
	out = append(out, t.observeCorrections(o.corrections, now)...)

	left := ""
	if o.curID != t.taskID {
		left = t.taskID
	}
	done := t.finishedSince(o.recent, left, now)
	out = append(out, done...)
	if left != "" && !t.tasks.reported(left) {
		t.tasks.add(left, true)
		out = append(out, finished(left, t.template, o.recent, now))
	}
	if o.curID != "" {
		t.tasks.add(o.curID, false)
		// An id that runs again, as a redelivered one does after a unit
		// restart, has a second end to report.
		if o.curID != t.taskID && !listedAsEnded(o.recent, o.curID) {
			t.tasks.reopen(o.curID)
		}
	}
	if o.curID != t.taskID {
		if o.curID != "" {
			addTask("task_started", "info", "started "+o.curTemplate, o.curID, o.curTemplate)
		}
		t.taskID, t.template, t.progress, t.progressAt, t.stuck = o.curID, o.curTemplate, o.curProgress, now, false
		t.anchor, t.anchorKnown = o.pos, o.posKnown
		return out
	}
	if o.curID != "" {
		switch {
		case o.curProgress != t.progress || t.moved(o):
			t.progress, t.progressAt, t.stuck = o.curProgress, now, false
			t.anchor, t.anchorKnown = o.pos, o.posKnown
		case o.posKnown && !t.anchorKnown:
			t.anchor, t.anchorKnown = o.pos, true
		case !t.stuck && now.Sub(t.progressAt) >= stuckAfter:
			t.stuck = true
			addTask("stuck", "warn", fmt.Sprintf("%s has not progressed for %ds", t.template, int(now.Sub(t.progressAt).Seconds())), o.curID, t.template)
		}
	}
	return out
}

func (t *track) moved(o observation) bool {
	if !o.posKnown || !t.anchorKnown {
		return false
	}
	dx, dy, dz := o.pos[0]-t.anchor[0], o.pos[1]-t.anchor[1], o.pos[2]-t.anchor[2]
	return dx*dx+dy*dy+dz*dz > movedBlocks*movedBlocks
}

// taskMemorySize is how many task ids a unit's track keeps, far more than the
// recent list holds.
const taskMemorySize = 64

// taskMemory is the latest task ids seen on a unit, and whether each one's end
// has been reported.
type taskMemory struct {
	done  map[string]bool
	order []string
}

func (m *taskMemory) known(id string) bool    { _, ok := m.done[id]; return ok }
func (m *taskMemory) reported(id string) bool { return m.done[id] }

func (m *taskMemory) add(id string, reported bool) {
	if m.done == nil {
		m.done = map[string]bool{}
	}
	if !m.known(id) {
		if len(m.order) == taskMemorySize {
			delete(m.done, m.order[0])
			m.order = m.order[1:]
		}
		m.order = append(m.order, id)
	}
	m.done[id] = m.done[id] || reported
}

func terminal(state string) bool {
	return state == "done" || state == "failed" || state == "cancelled"
}

// reopen forgets that a task's end was reported.
func (m *taskMemory) reopen(id string) { m.done[id] = false }

// listedAsEnded reports whether the recent list holds a final state for id.
func listedAsEnded(recent []recentTask, id string) bool {
	return slices.ContainsFunc(recent, func(r recentTask) bool { return r.ID == id && terminal(r.State) })
}

// finishedSince reports the tasks that finished since the last poll, oldest
// first, including any that started and ended between two polls and so were
// never seen as current. left is the task that stopped being current.
//
// The list is ordered by when tasks were created, newest first. A task never
// seen before is new only if it comes ahead of every task that was: one behind
// them is older, and is only back because the list made room. Order is used
// rather than the unit's times, which its clock can move.
//
// A full list of finished tasks holding nothing seen before is reported as
// tasks_missed: more may have come and gone between the two polls than it could
// hold. One still listing unfinished work has lost no ended task to a newer one.
func (t *track) finishedSince(recent []recentTask, left string, now time.Time) (out []Event) {
	var fresh []recentTask
	older := false
	for _, r := range recent {
		known := t.tasks.known(r.ID)
		if terminal(r.State) && t.recentSeeded && !t.tasks.reported(r.ID) && (known || r.ID == left || !older) {
			fresh = append(fresh, r)
		}
		older = older || known
	}
	if t.recentSeeded && !older && len(t.tasks.order) > 0 && len(recent) >= recentListSize &&
		!slices.ContainsFunc(recent, func(r recentTask) bool { return !terminal(r.State) }) {
		out = append(out, Event{At: now, Kind: "tasks_missed", Level: "warn", Text: "tasks ended faster than they could be read; some may not be recorded"})
	}
	// Oldest first into the memory too, so what it forgets is the oldest.
	for _, r := range slices.Backward(recent) {
		t.tasks.add(r.ID, terminal(r.State))
		if !terminal(r.State) && !listedAsEnded(recent, r.ID) {
			t.tasks.reopen(r.ID)
		}
	}
	t.recentSeeded = true
	for _, r := range slices.Backward(fresh) {
		template := r.Template
		if r.ID == left {
			template = t.template
		}
		out = append(out, finished(r.ID, template, recent, now))
	}
	return out
}

// finished reads how a task that left "current" ended from the unit's recent
// list. A task missing from it is reported as ended without a verdict rather
// than guessed done.
func finished(id, template string, recent []recentTask, now time.Time) Event {
	for _, r := range recent {
		if r.ID != id {
			continue
		}
		ev := Event{At: now, Task: id, Template: template, Took: r.took()}
		switch r.State {
		case "done":
			ev.Kind, ev.Level, ev.Text = "task_done", "ok", "finished "+template
			return ev
		case "cancelled":
			ev.Kind, ev.Level, ev.Text = "task_cancelled", "info", "cancelled "+template
			return ev
		default:
			text := "failed " + template
			if r.Reason != "" {
				text += ": " + r.Reason
			}
			ev.Kind, ev.Level, ev.Text, ev.Reason, ev.ReasonCode = "task_failed", "crit", text, r.Reason, r.ReasonCode
			return ev
		}
	}
	return Event{At: now, Kind: "task_ended", Level: "info", Text: template + " ended, outcome unknown", Task: id, Template: template}
}

// tidy keeps a unit's free-text reason to one short line before it reaches
// the feed.
func tidy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = strings.ToValidUTF8(s[:120], "")
	}
	return s
}

// Events returns the retained log, oldest first.
func (p *Poller) Events() []Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Event{}, p.feed...)
}

// SubscribeEvents delivers each new event. A reader that falls behind loses
// the oldest events rather than stalling the poller.
func (p *Poller) SubscribeEvents() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	p.mu.Lock()
	p.esubs[ch] = struct{}{}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		delete(p.esubs, ch)
		p.mu.Unlock()
	}
}

// Positions returns where each unit stands, in roster order.
func (p *Poller) Positions() []Position {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Position(nil), p.positions...)
}

// Born is an event as it happened, with where the unit stood at the moment.
// The position is the event's context, not its content: it goes to the
// history store, never to the public feed.
type Born struct {
	Event
	Pos Position
	// Session and Version are what the unit's state said when the event was
	// seen: the connection and crew build it happened under, as the unit
	// spelled them. Empty from a unit that does not report them.
	Session, Version string
}

// appendEventLocked sends only under p.mu, so the slot freed for a slow
// reader stays free. It returns the event as it was published, with the seq
// and identity the feed gave it, because that is the form history stores.
func (p *Poller) appendEventLocked(i int, e Event) Event {
	p.seq++
	e.Seq = p.seq
	e.Unit = p.units[i].ID
	e.Name = p.units[i].Name
	e.World = p.units[i].World
	e.Dim = p.positions[i].DimName
	e.Text = tidy(e.Text)
	p.feed = append(p.feed, e)
	if len(p.feed) > feedSize {
		p.feed = append([]Event(nil), p.feed[len(p.feed)-feedSize:]...)
	}
	for ch := range p.esubs {
		select {
		case ch <- e:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- e
		}
	}
	return e
}
