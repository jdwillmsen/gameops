package skill

import (
	"fmt"
	"maps"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// errLeaseLapsed ends a withdrawal that outlived its turn: another unit may
// have the chest by now, and the floor it was given may be out of date.
var errLeaseLapsed = fmt.Errorf("%w: the turn at the chest ran out", chestgate.ErrUnknown)

// errNoTurn ends a hurried visit whose turn has not come: what it holds up,
// a meal among them, matters more than waiting, and it is tried again later.
var errNoTurn = fmt.Errorf("%w: no turn at the chest yet", chestgate.ErrUnknown)

// gateOf is how the unit shares its chests, nil when it does not.
func gateOf(a Actuator) chestgate.Gate {
	for {
		soft, ok := a.(softStep)
		if !ok {
			break
		}
		a = soft.Actuator
	}
	if h, ok := a.(chestgate.Holder); ok {
		return h.ChestGate()
	}
	return nil
}

func chestAt(p protocol.BlockPos) chestclaim.Pos {
	return chestclaim.Pos{X: int(p.X()), Y: int(p.Y()), Z: int(p.Z())}
}

// chestTurn is a withdrawal's turn at a shared chest.
type chestTurn struct {
	visit chestgate.Visit
	// waited counts the ticks spent waiting for the turn.
	waited int
	// found and takenThen are what the chest held, and what had been taken,
	// when it was first looked into on this turn.
	found, takenThen map[string]int
	// told is what of the takings has been reported.
	told map[string]int
}

// spare says how many of each item the unit may still take. The chest's own
// count and the count at opening less what has been taken since are both
// used, the smaller winning, since either can lag the other.
func (t *chestTurn) spare(a Actuator, names map[int32]string, taken map[string]int) func(string) int {
	if t.visit == nil {
		return func(string) int { return math.MaxInt }
	}
	_, floor, _ := t.visit.Poll()
	now := chestItems(a, names)
	if t.found == nil {
		t.found, t.takenThen = now, maps.Clone(taken)
	}
	return func(name string) int {
		keep := floor[name]
		if keep <= 0 {
			return math.MaxInt
		}
		return max(min(now[name], t.found[name]-(taken[name]-t.takenThen[name]))-keep, 0)
	}
}

// end reports the turn.
func (t *chestTurn) end(taken map[string]int) {
	if t.visit == nil {
		return
	}
	u := chestgate.Usage{Found: t.found, Taken: map[string]int{}}
	for item, n := range taken {
		if n > t.told[item] {
			u.Taken[item] = n - t.told[item]
		}
	}
	t.visit.End(u)
	t.visit, t.found, t.takenThen, t.told = nil, nil, nil, maps.Clone(taken)
}
