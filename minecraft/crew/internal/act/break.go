package act

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// BreakPhase is one step of the block-breaking exchange. The server times the
// break itself, so a skill sends one Start and then waits for the block to
// turn to air.
type BreakPhase int

const (
	// BreakStart begins breaking; the server finishes the block on its own.
	BreakStart BreakPhase = iota
	// BreakContinue is optional: the break finishes without it.
	BreakContinue
	// BreakAbort ends a break. The server keeps it open after the block is
	// gone and destroys what is put back there, so a skill sends this when it
	// gives up and before it places into the cell it broke.
	BreakAbort
)

// BreakAction is a block action carried by one tick's input.
type BreakAction struct {
	Pos   protocol.BlockPos
	Face  int32
	Phase BreakPhase
}

func (b BreakAction) action() protocol.PlayerBlockAction {
	kind := int32(protocol.PlayerActionStartBreak)
	switch b.Phase {
	case BreakContinue:
		kind = protocol.PlayerActionContinueDestroyBlock
	case BreakAbort:
		kind = protocol.PlayerActionAbortBreak
	}
	return protocol.PlayerBlockAction{Action: kind, BlockPos: b.Pos, Face: b.Face}
}
