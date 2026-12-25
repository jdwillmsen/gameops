package skill

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// playerNear is where the unit stops short of a player, so that it does not
	// walk into them.
	playerNear = 2.5
	// playerLevel is how far above or below still counts as beside them.
	playerLevel = 2.0
	// playerReplan is the ticks between plans while the player moves.
	playerReplan = 10
	// playerMaxFails is how many plans in a row may fail before giving up.
	playerMaxFails = 6
	ticksPerSecond = 20
)

// The errors name no position: a task's reason reaches logs and the console.
var (
	errPlayerGone = errors.New("the player is out of sight")
	errPlayerFar  = errors.New("the player is farther than max_distance")
	errPlayerTime = errors.New("did not reach the player in max_seconds")
	errPlayerPath = errors.New("cannot find a way to the player")
	errPlayerDim  = errors.New("the unit changed dimension")
)

// PlayerWalk goes to a player the unit can see, once (come) or for a while
// (follow). It knows the player only from the unit's own entity view, and ends
// as soon as they leave it.
type PlayerWalk struct {
	world  path.Blocks
	self   func() belief.Snapshot
	each   func(func(belief.Entity))
	name   string
	follow bool
	far    float64
	ticks  int

	nav       *navigator
	navAt     int
	tick      int
	fails     int
	dimension int32
}

// NewPlayerWalk needs the entity source of a Guard. maxDistance is in blocks
// and seconds is how long to follow, or how long to try to come.
func NewPlayerWalk(world path.Blocks, self func() belief.Snapshot, player string, follow bool, maxDistance, seconds int, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	w := &PlayerWalk{world: world, self: self, name: player, follow: follow, far: float64(maxDistance), ticks: seconds * ticksPerSecond}
	if o.guard != nil {
		w.each = o.guard.Each
	}
	return w
}

func (w *PlayerWalk) Name() string {
	if w.follow {
		return "follow"
	}
	return "come"
}

func (w *PlayerWalk) Ready(s belief.Snapshot) error {
	if w.each == nil {
		return errors.New("the unit has no view of who is around it")
	}
	if !s.PositionKnown {
		return errors.New("the unit's position is not known yet")
	}
	w.dimension = s.Dimension
	return walkable(s)
}

// Resume plans afresh after a fight.
func (w *PlayerWalk) Resume() { w.nav = nil }

func (w *PlayerWalk) target() (belief.Entity, bool) {
	var found belief.Entity
	ok := false
	w.each(func(e belief.Entity) {
		if e.Player && strings.EqualFold(e.Name, w.name) {
			found, ok = e, true
		}
	})
	return found, ok
}

func (w *PlayerWalk) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	s := w.self()
	if s.Dimension != w.dimension {
		return Failed, errPlayerDim
	}
	e, ok := w.target()
	if !ok {
		return Failed, errPlayerGone
	}
	p := a.Pose()
	dx, dy, dz := float64(e.Pos.X()-p.Feet.X()), float64(e.Pos.Y()-p.Feet.Y()), float64(e.Pos.Z()-p.Feet.Z())
	flat := math.Hypot(dx, dz)
	if math.Hypot(flat, dy) > w.far {
		return Failed, errPlayerFar
	}
	w.tick++
	beside := flat <= playerNear && math.Abs(dy) <= playerLevel
	if beside && !w.follow {
		return Done, nil
	}
	if w.tick > w.ticks {
		if w.follow {
			return Done, nil
		}
		return Failed, errPlayerTime
	}
	if beside {
		w.nav, w.fails = nil, 0
		return w.look(a, p, dx, dz)
	}
	goal := cellOf([3]float32(e.Pos))
	if w.nav == nil || (w.tick-w.navAt >= playerReplan && moved(w.nav.goal, goal) && !w.nav.holds(goal)) {
		w.nav, w.navAt = newNavigator(w.world, goal, playerNear), w.tick
	}
	st, err := w.nav.step(a)
	var te tickError
	if errors.As(err, &te) {
		return Failed, te.err
	}
	switch st {
	case Running:
		return Running, nil
	case Done:
		w.nav, w.fails = nil, 0
		return w.look(a, p, dx, dz)
	}
	w.nav = nil
	if w.fails++; w.fails >= playerMaxFails {
		return Failed, errPlayerPath
	}
	return w.look(a, p, dx, dz)
}

// look stands still and faces the player.
func (w *PlayerWalk) look(a Actuator, p act.Pose, dx, dz float64) (Status, error) {
	yaw := p.Yaw
	if dx != 0 || dz != 0 {
		yaw = float32(math.Atan2(-dx, dz) * 180 / math.Pi)
	}
	if err := a.Tick(act.Input{Yaw: yaw}); err != nil {
		return Failed, err
	}
	return Running, nil
}

// moved says the player has left the cell planned for by more than a step.
func moved(planned, now protocol.BlockPos) bool {
	return abs32(planned.X()-now.X())+abs32(planned.Z()-now.Z())+abs32(planned.Y()-now.Y()) > 1
}
