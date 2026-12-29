package skill

import (
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	// trapWait is the hold after the first failed climb, doubling with each one
	// after it up to trapWaitMax. The cap is short, as what traps a unit can
	// change under it: a block falls, or somebody breaks it or hands it blocks.
	trapWait    = 30 * time.Second
	trapWaitMax = 5 * time.Minute
	// trapLook is the ticks between looks for a way out while holding, each of
	// which is a whole path search.
	trapLook = 40
)

// TrapMemory carries failed climbs from one task to the next, so a unit that
// cannot get out does not try again as fast as it is given work.
type TrapMemory struct {
	now func() time.Time
	at  protocol.BlockPos
	dim int32
	// head is the block that stood at head height; another there is news.
	head  string
	fails int
	until time.Time
	why   string
	said  bool
}

func NewTrapMemory() *TrapMemory { return &TrapMemory{now: time.Now} }

// near says a climb from at is another try at the same trap: a climb may walk
// to a column some way off before it fails.
func (m *TrapMemory) near(dim int32, at protocol.BlockPos, head string) bool {
	dx, dy, dz := at.X()-m.at.X(), at.Y()-m.at.Y(), at.Z()-m.at.Z()
	return m.fails > 0 && dim == m.dim && head == m.head && max(dx, -dx) <= climbReach && max(dy, -dy) <= 2 && max(dz, -dz) <= climbReach
}

// held is how long a climb from at is still to wait, and why.
func (m *TrapMemory) held(dim int32, at protocol.BlockPos, head string) (time.Duration, string) {
	if m == nil || !m.near(dim, at, head) {
		return 0, ""
	}
	return max(m.until.Sub(m.now()), 0), m.why
}

func (m *TrapMemory) failed(dim int32, at protocol.BlockPos, head string, why error) {
	if m == nil {
		return
	}
	if !m.near(dim, at, head) {
		m.at, m.dim, m.head, m.fails, m.said = at, dim, head, 0, false
	}
	m.fails++
	m.why = why.Error()
	m.until = m.now().Add(min(trapWait<<min(m.fails-1, 8), trapWaitMax))
}

// say is true once for each trap.
func (m *TrapMemory) say() bool {
	first := !m.said
	m.said = true
	return first
}

func (m *TrapMemory) cleared() {
	if m != nil {
		m.fails = 0
	}
}
