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
	// kitHoldRetry is the least time between tries of a hold that keeps
	// failing, so that a broken console is not sent two more commands ahead of
	// every other one.
	kitHoldRetry = 5 * time.Second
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
	tried  map[string]time.Time
	lapsed bool
}

func (k *kitHold) Exec(cmd string) (string, error) {
	k.keep()
	return k.Console.Exec(cmd)
}

func (k *kitHold) start(names []string) {
	k.names, k.held, k.tried, k.lapsed = names, map[string]time.Time{}, map[string]time.Time{}, false
	for _, n := range names {
		k.set(n)
		// Kitting goes on regardless, so a unit not yet held was open to the
		// pack while it was being emptied.
		if _, ok := k.held[n]; !ok {
			k.lapsed = true
			k.logf("arena: WARNING: %s was kitted without a kit pack hold", n)
		}
	}
}

func (k *kitHold) keep() {
	for _, n := range k.names {
		if k.now().Sub(k.held[n]) >= kitHoldRenew && k.now().Sub(k.tried[n]) >= kitHoldRetry {
			k.set(n)
		}
	}
}

// set holds one unit, trying again at once if that failed or took so long that
// the hold is already due.
func (k *kitHold) set(name string) {
	for try := 0; try < 2; try++ {
		sent := k.now()
		k.tried[name] = sent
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

// keptConsole checks the hold's age before a command sent by another of the
// duel's consoles.
type keptConsole struct {
	Console
	hold *kitHold
}

func (c keptConsole) Exec(cmd string) (string, error) {
	c.hold.keep()
	return c.Console.Exec(cmd)
}

// watch sends a policy's tag commands through the age check too: arming a
// duel sends many of them. The returned func undoes it.
func (k *kitHold) watch(p TargetPolicy) func() {
	switch p := p.(type) {
	case *ConsolePolicy:
		inner := p.Console
		p.Console = keptConsole{Console: inner, hold: k}
		return func() { p.Console = inner }
	case *SquadPolicy:
		return k.watch(p.Tags)
	}
	return func() {}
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
