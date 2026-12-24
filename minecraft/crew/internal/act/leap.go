package act

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// Leap is a jump over a gap, kept with the unit's body because whatever
// steers it may be replaced while the unit is still in the air.
type Leap struct {
	// Under is set from the takeoff until the landing has been judged.
	Under bool
	// To is the cell the jump is bound for, and FromY the height it left.
	To    protocol.BlockPos
	FromY float32
	// Took and Seen are the tick counts at the takeoff and when it was last
	// steered, so one long abandoned is not judged by a later walk.
	Took, Seen uint64
	// Missed counts the falls short of each cell, over every walk.
	Missed map[protocol.BlockPos]int
}

// Leap is the unit's jump record. Only the goroutine that steps the unit's
// skills touches it.
func (a *Actuator) Leap() *Leap { return &a.leap }
