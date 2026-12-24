package skill

import (
	"math"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

// leapMemory is how long a jump nothing has steered is still taken to be under
// way, well over any fall a plan makes.
const leapMemory = 40

// leapOf is the unit's jump record, with anything too old to mean something to
// this walk dropped from it.
func leapOf(a Actuator) *act.Leap {
	j := a.Leap()
	if j.Under && a.Ticks()-j.Seen > leapMemory {
		j.Under = false
	}
	if j.Fell && a.Ticks()-j.FellAt > leapMemory {
		j.Fell = false
	}
	return j
}

// towardLeap is the input that carries a unit on to the cell it jumped for.
func towardLeap(p act.Pose, j *act.Leap) act.Input {
	c := centre(j.To)
	return act.Input{Forward: 1, Yaw: float32(math.Atan2(-float64(c.X()-p.Feet.X()), float64(c.Z()-p.Feet.Z())) * 180 / math.Pi)}
}

// FlyOn spends this tick finishing a jump the unit is in the middle of, and
// says whether it did. A skill picked up again may do something other than
// walk first, and a unit that stops steering over a gap falls into it.
func FlyOn(a Actuator) bool {
	j := leapOf(a)
	p := a.Pose()
	if !j.Under || p.OnGround || a.Ticks()-j.Took >= holdTicks {
		return false
	}
	j.Seen = a.Ticks()
	// A failed write means the session is ending, which the read loop reports.
	_ = a.Tick(towardLeap(p, j))
	return true
}
