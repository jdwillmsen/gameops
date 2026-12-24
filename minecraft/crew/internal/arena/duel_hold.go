package arena

import (
	"strings"
	"time"
)

const (
	// kitHoldRenew is how old a hold may grow before it is set again.
	kitHoldRenew = 15 * time.Second
	// kitHoldLasts is the least a hold can be relied on: the countdown's first
	// step may fall right after it is set.
	kitHoldLasts = (kitPackHold - 1) * 2 * time.Second
)

// kitHold keeps the lab's unit-kit pack off a duel's units. The hold counts
// down on the server, so that a killed director cannot leave the pack off, and
// a round outlasts it. It wraps the console so that its age is checked before
// every command, however slow each one is.
type kitHold struct {
	Console
	logf  func(string, ...any)
	now   func() time.Time
	names []string
	// held is when the last hold that landed for each unit was sent.
	held   map[string]time.Time
	lapsed bool
}

func (k *kitHold) Exec(cmd string) (string, error) {
	k.keep()
	return k.Console.Exec(cmd)
}

func (k *kitHold) start(names []string) {
	k.names, k.held, k.lapsed = names, map[string]time.Time{}, false
	for _, n := range names {
		k.set(n)
	}
}

func (k *kitHold) keep() {
	for _, n := range k.names {
		if k.now().Sub(k.held[n]) >= kitHoldRenew {
			k.set(n)
		}
	}
}

// set holds one unit, trying again at once if that failed or took so long that
// the hold is already due.
func (k *kitHold) set(name string) {
	for try := 0; try < 2; try++ {
		sent := k.now()
		out, err := k.Console.Exec(kitPackHoldCommand(name, kitPackHold))
		if err != nil || strings.Contains(out, "No targets matched") {
			k.logf("arena: could not hold the kit pack off %s: %v %s", name, err, strings.TrimSpace(out))
			continue
		}
		if before, ok := k.held[name]; ok && k.now().Sub(before) >= kitHoldLasts {
			k.lapsed = true
			k.logf("arena: WARNING: the kit pack hold on %s may have lapsed", name)
		}
		k.held[name] = sent
		if k.now().Sub(sent) < kitHoldRenew {
			return
		}
	}
}

// mayHaveLapsed says whether the pack had any chance to act on a held unit.
func (k *kitHold) mayHaveLapsed() bool {
	for _, n := range k.names {
		if k.now().Sub(k.held[n]) >= kitHoldLasts {
			return true
		}
	}
	return k.lapsed
}

// release is best effort: a hold that cannot be released expires by itself,
// and a lab without the pack has no such objective.
func (k *kitHold) release() {
	names := k.names
	k.names = nil
	for _, n := range names {
		if _, err := k.Console.Exec(kitPackHoldCommand(n, 0)); err != nil {
			k.logf("arena: could not release the kit pack hold for %s: %v", n, err)
		}
	}
}
