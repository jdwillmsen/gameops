// Package statusapi serves what crew believes about itself. It is read-only
// and unauthenticated, so it must only be reachable from where crew-control
// and the probes run: config defaults its address to loopback.
package statusapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
)

// recentTasks is how much history the state body carries.
const recentTasks = 5

type Source interface {
	Snapshot() belief.Snapshot
}

// TaskSource is the read side of the task runner. It has no way to submit or
// cancel, so the unauthenticated routes cannot be made to.
type TaskSource interface {
	List() []task.Task
}

// FightSource is the read side of a warrior's fight counts; ok is false for a
// unit that keeps none.
type FightSource interface {
	Stats() (life.FightSummary, bool)
}

// Option adds an optional part to the state body.
type Option func(*options)

type options struct {
	phase     func() string
	planDue   func() bool
	scaffold  func() Scaffold
	grid      func() *bool
	fight     FightSource
	tactics   TacticsSource
	sightings SightingSource
	entities  func(func(belief.Entity))
	nearby    NearbySource
	movement  MovementSource
}

// NearbySource counts the mobs and players around a position.
type NearbySource interface {
	Nearby(eye [3]float32) life.Nearby
}

// WithNearby reports how many hostile mobs and players are near the unit as
// "threat" in /v1/state.
func WithNearby(n NearbySource) Option { return func(o *options) { o.nearby = n } }

// Scaffold is the temporary blocks a unit still has standing, and whether it
// has stopped trying to remove them.
type Scaffold struct {
	Standing int  `json:"standing"`
	GaveUp   bool `json:"gave_up,omitempty"`
}

// WithScaffold reports them as "scaffold" in /v1/state while any stand.
func WithScaffold(f func() Scaffold) Option { return func(o *options) { o.scaffold = f } }

// WithGrid adds whether a crafting grid holds something, as "grid_held" in the
// state.
func WithGrid(f func() *bool) Option { return func(o *options) { o.grid = f } }

// PlanView is a unit's standing work as "plan" in /v1/state. A unit with no
// plan sends none.
type PlanView struct {
	// Due says the plan has work the unit ought to be doing now.
	Due bool `json:"due"`
}

// WithPlan reports the standing plan.
func WithPlan(due func() bool) Option { return func(o *options) { o.planDue = due } }

// MovementSource is the read side of a unit's movement counts.
type MovementSource interface {
	Corrections() uint64
}

// WithMovement reports how often the server has overruled the unit's
// predicted movement as "movement" in /v1/state. A controller reads the
// growth of the count to tell a unit the server keeps pulling back from one
// that is merely not progressing.
func WithMovement(m MovementSource) Option { return func(o *options) { o.movement = m } }

// EntityView is one entity as a harness reads it back. Positions make it
// unfit for a real lab, so WithEntities is wired only for a preview server.
type EntityView struct {
	ID          uint64     `json:"id"`
	UniqueID    int64      `json:"unique_id"`
	Type        string     `json:"type"`
	Name        string     `json:"name,omitempty"`
	CustomName  string     `json:"custom_name,omitempty"`
	Pos         [3]float32 `json:"pos"`
	Tamed       bool       `json:"tamed"`
	Sitting     bool       `json:"sitting"`
	Angry       bool       `json:"angry"`
	Owner       int64      `json:"owner,omitempty"`
	Target      int64      `json:"target,omitempty"`
	Health      float32    `json:"health"`
	HealthKnown bool       `json:"health_known"`
}

// WithEntities lists every entity the unit knows of as "entities" in /v1/state.
func WithEntities(each func(func(belief.Entity))) Option {
	return func(o *options) { o.entities = each }
}

// WithFight reports a warrior's fight counts under the tasks in /v1/state.
func WithFight(f FightSource) Option { return func(o *options) { o.fight = f } }

// SightingSource is the read side of what the unit has seen of other
// entities; ok is false for a unit that keeps none.
type SightingSource interface {
	Sightings() (life.Sightings, bool)
}

// WithSightings reports the first health reading and flag states of each mob
// type as "seen" in /v1/state, which is how a lab check reads them back
// without the unit's log.
func WithSightings(s SightingSource) Option { return func(o *options) { o.sightings = s } }

// Tactics is what a unit is fighting with, so a trainer can confirm a pushed
// profile took hold on the unit and not only on the squad route.
type Tactics struct {
	Profile string `json:"profile"`
	// Hash is the profile's tactics.Hash, the identity the squad route and an
	// approval use; empty only when the profile cannot be hashed.
	Hash string `json:"hash"`
	// AppliedAt is when the unit's profile sync last swapped it in; absent
	// for a unit that has no sync and runs the shipped behaviour.
	AppliedAt *time.Time `json:"applied_at,omitempty"`
	// TrainingEnabled is the kill switch as the unit last read it; absent
	// for a unit that does not read one.
	TrainingEnabled *bool `json:"training_enabled,omitempty"`
}

// TacticsSource is the read side of a unit's tuning.
type TacticsSource interface {
	Tactics() Tactics
}

// WithTactics reports the unit's tuning as "tactics" in /v1/state.
func WithTactics(t TacticsSource) Option { return func(o *options) { o.tactics = t } }

// WithPhase reports what f says as "phase" in /v1/state, when it says
// anything.
func WithPhase(f func() string) Option { return func(o *options) { o.phase = f } }

// Unit is who the state belongs to: a fixed id and the in-game name. Role is
// the unit's CREW_ROLE, empty when it has none. It rides here, not on the
// squad hello, because builder roles never join a squad.
type Unit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
}

type stateBody struct {
	Version string `json:"version"`
	// SessionID names the unit's current connection to the game server, so a
	// controller can tell the events of one connection from the next. Absent
	// before the first connect.
	SessionID string          `json:"session_id,omitempty"`
	Unit      Unit            `json:"unit"`
	State     belief.Snapshot `json:"state"`
	Tasks     tasksView       `json:"tasks"`
	// Phase is "draining" or "parked" for a unit being taken out of service,
	// and absent for one in service.
	Phase string `json:"phase,omitempty"`
	// Tactics is absent for a unit that has no tuning to report.
	Tactics *Tactics  `json:"tactics,omitempty"`
	Plan    *PlanView `json:"plan,omitempty"`
	// Scaffold is absent while nothing temporary stands.
	Scaffold *Scaffold `json:"scaffold,omitempty"`
	// Seen is absent for a unit that keeps no sightings.
	Seen *life.Sightings `json:"seen,omitempty"`
	// Threat counts the hostiles and players close by; absent until the unit
	// knows where it is, because a placeholder position counts the wrong
	// neighbours.
	Threat *life.Nearby `json:"threat,omitempty"`
	// Movement is absent from a unit that keeps no count.
	Movement *movementView `json:"movement,omitempty"`
	// Entities is absent unless the unit is a harness unit.
	Entities []EntityView `json:"entities,omitempty"`
}

// movementView counts from the unit's start, and survives a reconnect, so a
// reader tells a restart from a quiet spell by the count going down.
type movementView struct {
	Corrections uint64 `json:"corrections"`
}

type tasksView struct {
	Current *task.Task `json:"current"`
	// Recent is newest first and never includes Current.
	Recent []task.Task `json:"recent"`
	// Fight is the warrior's swings, hits, damage and deaths; absent for a
	// unit that keeps none.
	Fight *life.FightSummary `json:"fight,omitempty"`
}

func viewTasks(src TaskSource) tasksView {
	v := tasksView{Recent: []task.Task{}}
	if src == nil {
		return v
	}
	all := src.List()
	for i := len(all) - 1; i >= 0; i-- {
		switch {
		case all[i].State == task.Running && v.Current == nil:
			cur := all[i]
			v.Current = &cur
		case len(v.Recent) < recentTasks:
			v.Recent = append(v.Recent, all[i])
		}
	}
	return v
}

// Handler serves the status routes. tasks may be nil, which reports no tasks.
func Handler(src Source, version string, unit Unit, tasks TaskSource, opts ...Option) http.Handler {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		s := src.Snapshot()
		// Out of the world on purpose is not a fault for an orchestrator to
		// raise.
		parked := !s.Spawned && o.phase != nil && o.phase() == drain.PhaseParked
		if !parked && (!s.Spawned || s.Dead) {
			http.Error(w, "not in the world", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /v1/state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		view := viewTasks(tasks)
		var phase string
		if o.phase != nil {
			phase = o.phase()
		}
		if o.fight != nil {
			if s, ok := o.fight.Stats(); ok {
				view.Fight = &s
			}
		}
		// Asked before the snapshot, so that something on its way out of a
		// grid shows in one of the two.
		var grid *bool
		if o.grid != nil {
			grid = o.grid()
		}
		body := stateBody{Version: version, SessionID: sessionid.Current(), Unit: unit, State: src.Snapshot(), Tasks: view, Phase: phase}
		body.State.GridHeld = grid
		if o.nearby != nil && body.State.Spawned && body.State.PositionKnown {
			n := o.nearby.Nearby(body.State.Position)
			body.Threat = &n
		}
		if o.planDue != nil {
			body.Plan = &PlanView{Due: o.planDue()}
		}
		if o.movement != nil {
			body.Movement = &movementView{Corrections: o.movement.Corrections()}
		}
		if o.tactics != nil {
			t := o.tactics.Tactics()
			body.Tactics = &t
		}
		if o.sightings != nil {
			if s, ok := o.sightings.Sightings(); ok {
				body.Seen = &s
			}
		}
		if o.scaffold != nil {
			if s := o.scaffold(); s.Standing > 0 {
				body.Scaffold = &s
			}
		}
		if o.entities != nil {
			body.Entities = []EntityView{}
			o.entities(func(e belief.Entity) {
				body.Entities = append(body.Entities, EntityView{ID: e.ID, UniqueID: e.UniqueID, Type: e.Type, Name: e.Name, CustomName: e.CustomName,
					Pos: e.Pos, Tamed: e.Tamed, Sitting: e.Sitting, Angry: e.Angry, Owner: e.Owner, Target: e.Target, Health: e.Health, HealthKnown: e.HealthKnown})
			})
			sort.Slice(body.Entities, func(i, j int) bool { return body.Entities[i].ID < body.Entities[j].ID })
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	// The process-wide registry: packages register their own metrics at init,
	// so this stays the one place metrics are exposed.
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux
}
