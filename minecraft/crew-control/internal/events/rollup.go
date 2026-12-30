package events

import (
	"encoding/json"
	"fmt"
	"time"
)

// KindTaskRollup stands for a run of short finished tasks from one unit; see
// Collapser. These two are the only kinds this package defines: every other
// kind is whatever the poller derives, stored as given, so a new one is code
// in the producer and no migration (the column is deliberately not
// constrained).
const KindTaskRollup = "task_rollup"

// KindIdleRollup is the same roll-up as stored before short hauls counted as
// work, with an outcome of noop. Nothing writes it; readers treat it as
// KindTaskRollup until retention has dropped the last row.
const KindIdleRollup = "idle_rollup"

const (
	// shortMax is how fast a foldable task must finish to be rolled up.
	// Nearly every haul does, and a row for each start and finish would be
	// most of the table.
	shortMax = 2 * time.Second
	// rollupWindow is the clock minute one roll-up row stays inside, so a
	// per-minute rate reads each task in the minute it finished, and a crash
	// loses at most this much of a count.
	rollupWindow = time.Minute
	// holdMax is how long a task start waits for its verdict. shortMax plus a
	// poll or two: past this the task is evidently not a short one.
	holdMax = 5 * time.Second
)

// foldTemplates are the task templates that finish often enough for one row
// each to swamp the history.
var foldTemplates = map[string]bool{"haul": true}

// Hint is what the roll-up needs to know about an event beyond what a row
// stores: the task's raw id (the poller's ids are not all UUIDs, so the row's
// task_id cannot pair a start with its finish), its template, and how long it
// ran. Took is zero when unknown, and an unknown duration is never rolled up.
type Hint struct {
	Task     string
	Template string
	Took     time.Duration
	// ReasonCode is the unit's closed code for a failed task; empty from an
	// older unit.
	ReasonCode string
}

// unrelatedKinds pass through the collapser untouched.
var unrelatedKinds = map[string]bool{"inventory_changed": true, "lifecycle": true, "movement_clip": true}

func (h Hint) foldTemplate() bool { return foldTemplates[h.Template] }

// foldable reports whether a finished-task event goes into a roll-up: the task
// succeeded, its template is a frequent one, and it was over within shortMax.
// A failure, a cancellation, an unknown outcome or an unknown duration is
// never folded away.
func (h Hint) foldable(kind string) bool {
	return kind == "task_done" && h.foldTemplate() && h.Took > 0 && h.Took <= shortMax
}

// Collapser turns a run of short tasks into one row per unit, template and
// minute: the first finish as the row's time, the count, and the last finish
// in the payload. Without it a hauling unit would write a start and a finish
// for every second or two of work.
//
// A haul is only known to be short when it finishes, so a start of a foldable
// template is held until then: dropped with its finish when it was short,
// released unchanged when it was not. Any other event from the unit closes its
// open roll-up first, so the stream stays in order and a roll-up never spans
// something that happened.
//
// Collapser is not safe for concurrent use; the writer's one goroutine owns it.
type Collapser struct {
	units map[string]*unitFold
}

type unitFold struct {
	held     *Event
	heldHint Hint
	roll     *rollup
}

type rollup struct {
	unit        string
	template    string
	world       string
	first, last time.Time
	count       int
	// total is the summed run time, so a roll-up still says how much of the
	// unit's minute went to these tasks.
	total time.Duration
}

func NewCollapser() *Collapser { return &Collapser{units: map[string]*unitFold{}} }

func (c *Collapser) unit(id string) *unitFold {
	u := c.units[id]
	if u == nil {
		u = &unitFold{}
		c.units[id] = u
	}
	return u
}

// Push takes one event and returns what is ready to store, in order. The
// event's own time (not the wall clock) places everything, so a replay of the
// same events collapses the same way.
func (c *Collapser) Push(e Event, h Hint) []Event {
	u := c.unit(e.Unit)
	var out []Event
	switch {
	case unrelatedKinds[e.Kind]:
		// Not part of any task's story: it must not close the roll-up or
		// release the held start that the unit's run is still building.
		out = append(out, e)
	case e.Kind == "task_started" && h.foldTemplate():
		// A second start while one is held means the first never finished in
		// view; it is real history.
		out = u.release(out)
		u.held, u.heldHint = &e, h
	case h.foldable(e.Kind):
		if u.held != nil && u.heldHint.Task == h.Task {
			u.held = nil
		} else {
			out = u.release(out)
		}
		out = u.fold(out, e, h)
	default:
		out = u.closeRoll(out)
		out = u.release(out)
		out = append(out, e)
	}
	return out
}

// Expire releases what has waited long enough as of now: a held start whose
// finish never came, and a roll-up whose minute is over. The writer calls
// it on its tick, so a unit that goes quiet does not strand its last count.
func (c *Collapser) Expire(now time.Time) []Event {
	var out []Event
	for _, u := range c.units {
		if u.held != nil && now.Sub(u.held.At) >= holdMax {
			out = u.release(out)
		}
		if u.roll != nil && now.Truncate(rollupWindow).After(u.roll.first.Truncate(rollupWindow)) {
			out = u.closeRoll(out)
		}
	}
	return out
}

// Flush releases everything still open, for shutdown.
func (c *Collapser) Flush() []Event {
	var out []Event
	for _, u := range c.units {
		out = u.closeRoll(out)
		out = u.release(out)
	}
	return out
}

func (u *unitFold) release(out []Event) []Event {
	if u.held == nil {
		return out
	}
	// The roll-up closes before the held start, which happened after it.
	out = u.closeRoll(out)
	out = append(out, *u.held)
	u.held = nil
	return out
}

func (u *unitFold) fold(out []Event, e Event, h Hint) []Event {
	if u.roll != nil && (u.roll.template != h.Template || u.roll.world != e.World() || !e.At.Truncate(rollupWindow).Equal(u.roll.first.Truncate(rollupWindow))) {
		out = u.closeRoll(out)
	}
	if u.roll == nil {
		u.roll = &rollup{unit: e.Unit, template: h.Template, world: e.World(), first: e.At}
	}
	u.roll.count++
	u.roll.total += h.Took
	u.roll.last = e.At
	return out
}

func (u *unitFold) closeRoll(out []Event) []Event {
	r := u.roll
	if r == nil {
		return out
	}
	u.roll = nil
	text := fmt.Sprintf("%d short %s tasks done", r.count, r.template)
	payload, _ := json.Marshal(struct {
		Text     string    `json:"text"`
		Template string    `json:"template"`
		Count    int       `json:"count"`
		Last     time.Time `json:"last"`
		TotalMS  int64     `json:"total_ms"`
		World    string    `json:"world,omitempty"`
	}{text, r.template, r.count, r.last, r.total.Milliseconds(), r.world})
	ms := int(r.total.Milliseconds())
	return append(out, Event{Unit: r.unit, At: r.first, Kind: KindTaskRollup, Severity: SevOK, Payload: payload,
		DurationMS: &ms, Outcome: OutcomeOK})
}
