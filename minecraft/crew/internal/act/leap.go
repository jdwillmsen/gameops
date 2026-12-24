package act

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// LeapSlack is how far below the takeoff a landing may be and still have made
// the jump, in blocks.
const LeapSlack = 0.3

// Leap is a jump over a gap, kept with the unit's body because whatever
// steers it may be replaced while the unit is still in the air.
type Leap struct {
	// Under is set from the takeoff until the landing.
	Under bool
	// To is the cell the jump is bound for, and FromY the height it left.
	To    protocol.BlockPos
	FromY float32
	// Took and Seen are the tick counts at the takeoff and when it was last
	// steered, so one long abandoned is not flown to by a later walk.
	Took, Seen uint64
	// Fell says a jump came down short, at tick FellAt, and no walk has heard
	// of it yet.
	Fell   bool
	FellAt uint64
	// Missed counts the falls short of each cell, over every walk, until a
	// jump to it is made.
	Missed map[protocol.BlockPos]int
}

// landed judges a jump the moment the unit is down, whatever is steering it by
// then.
func (l *Leap) landed(y float32, tick uint64) {
	l.Under = false
	if y >= l.FromY-LeapSlack {
		delete(l.Missed, l.To)
		return
	}
	if l.Missed == nil {
		l.Missed = map[protocol.BlockPos]int{}
	}
	l.Missed[l.To]++
	l.Fell, l.FellAt = true, tick
}

// drop forgets the jump under way: a unit moved by the server, or dead, is no
// longer on it.
func (l *Leap) drop() { l.Under, l.Fell = false, false }

// Leap is the unit's jump record. Only the goroutine that steps the unit's
// skills may touch what it points to.
func (a *Actuator) Leap() *Leap { return &a.leap }
