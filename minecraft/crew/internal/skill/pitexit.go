package skill

import (
	"errors"
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

// pitClimbs bounds how often one trip pillars out, so ground that keeps
// swallowing the unit ends in a failure.
const pitClimbs = 2

var errShutInPit = errors.New("shut in a pit")

// pitExit pillars a unit out of a pit that no walk gets it out of.
type pitExit struct {
	// journal records the pillar, so it is taken down again. Without one
	// nothing is ever placed.
	journal *scaffold.Journal
	log     Logger
	traps   *TrapMemory
	cl      *climber
	climbs  int
	// why is the failure the trip ends with if the climb comes to nothing.
	why error
}

// shutIn says whether there is a pit to get the unit out of.
func (e *pitExit) shutIn(world path.Blocks, p act.Pose) bool {
	// A unit with its head inside a block is shut in by that alone.
	at := cellOf(p.Feet.Add(mgl32.Vec3{0, 0.01, 0}))
	return e.journal != nil && (inPit(world, p.Feet) || (&climber{world: world}).filled(up(at, 1)))
}

// start begins a climb toward goal, or says why there is to be none.
func (e *pitExit) start(world path.Blocks, self func() belief.Snapshot, goal protocol.BlockPos, reason error) error {
	if e.climbs >= pitClimbs {
		return reason
	}
	// Refused whole, as a pillar cut short gets the unit nowhere.
	if e.journal.AwayRoom() < climbMax {
		if e.log != nil {
			e.log.Info("climb_refused", map[string]any{"error": scaffold.ErrAwayFull.Error()})
		}
		return fmt.Errorf("%w: %w", reason, scaffold.ErrAwayFull)
	}
	e.climbs++
	e.why = reason
	dim := self().Dimension
	e.cl = &climber{world: world, self: self, goal: goal, log: e.log, traps: e.traps, besideFirst: true,
		record: func(c protocol.BlockPos, name string) error { return e.journal.AddAway(dim, c, name) }}
	return nil
}

// step does one tick of the climb. done says the unit can walk on.
func (e *pitExit) step(a Actuator) (done bool, err error) {
	done, err = e.cl.step(a)
	if err != nil {
		return false, fmt.Errorf("%w: climbing out: %w", e.why, err)
	}
	if done {
		e.cl = nil
	}
	return done, nil
}

// waiting says why a climb is holding off.
func (e *pitExit) waiting() (string, bool) {
	if e.cl == nil {
		return "", false
	}
	return e.cl.waiting, e.cl.waiting != ""
}

func (e *pitExit) stop(a Actuator) {
	if e.cl != nil {
		e.cl.stop(a)
	}
}

// interrupt drops a climb a fight moved the unit off; what it built is
// recorded. A climb interrupted before its first block is not one spent.
func (e *pitExit) interrupt() {
	if e.cl == nil {
		return
	}
	if e.cl.built == 0 && !e.cl.placed {
		e.climbs--
	}
	e.cl = nil
}
