package arena

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A testfor that matches nothing does not show a death: it misses a living mob
// in an unloaded chunk, and one that dug away. That mob keeps its scoreboard
// entry, and a dead one loses it.
const (
	waveMark = "crew_arena"
	bossMark = "crew_boss"

	// markTries is how many seconds a dead mob may take to leave the
	// scoreboard: it keeps its entry until its death animation ends.
	markTries = 10
)

// turnsInto lists the mobs the Overworld changes into another type some seconds
// after the summon. The new mob keeps neither the tag nor the scoreboard entry,
// so only its type shows it is still there.
var turnsInto = map[string]string{
	"hoglin":       "zoglin",
	"piglin":       "zombie_pigman",
	"piglin_brute": "zombie_pigman",
}

// holdCommand restarts a mob's countdown to that change: the event takes the
// running timer away, and the mob's own sensor starts a new one of 15 seconds.
func holdCommand(selector string) string {
	return "event entity " + selector + " stop_zombification_event"
}

// holdChanges keeps the fight's mobs as they were summoned. It has to run more
// often than the countdown; a mob that changes anyway is still found by turned.
func (d *Director) holdChanges(mobs []string) error {
	sent := map[string]bool{}
	for _, mob := range mobs {
		kind, _, ok := changes(mob)
		if !ok || sent[kind] {
			continue
		}
		sent[kind] = true
		if _, err := d.exec(holdCommand("@e[tag=" + waveTag + ",type=" + kind + "]")); err != nil {
			return err
		}
	}
	return nil
}

// changes returns what the Overworld makes of a mob, and its bare type name.
func changes(mob string) (kind, into string, ok bool) {
	kind = strings.TrimPrefix(mob, "minecraft:")
	into, ok = turnsInto[kind]
	return kind, into, ok
}

// turnedSelectors finds, inside the arena, what the named mobs may have become.
func (d *Director) turnedSelectors(mobs []string) []string {
	var out []string
	for _, mob := range mobs {
		_, into, ok := changes(mob)
		if !ok {
			continue
		}
		c, r := d.Layout.Center, d.Layout.OuterRadius
		if r <= 0 {
			r = d.Layout.FloorRadius
		}
		// With no bound, one stray mob anywhere would void every fight.
		if r <= 0 {
			continue
		}
		sel := fmt.Sprintf("@e[type=%s,x=%d,y=%d,z=%d,r=%d]", into, c.X, c.Y, c.Z, r)
		if !slices.Contains(out, sel) {
			out = append(out, sel)
		}
	}
	return out
}

// turned reports whether one of the mobs is now standing in the arena as
// something else.
func (d *Director) turned(mobs []string) (bool, error) {
	for _, sel := range d.turnedSelectors(mobs) {
		n, err := d.countCmd("testfor "+sel, "changed mobs")
		if err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}

// changed reports whether one of the mobs has turned into something else during
// this fight. It stays so once seen, as the new mob can die before the fight
// ends, and the reason is logged once.
func (d *Director) changed(mobs []string) (bool, error) {
	if d.sawChange {
		return true, nil
	}
	found, err := d.turned(mobs)
	if found {
		d.sawChange = true
		d.logf("arena: a mob changed type before a hold reached it, so this fight is not scored")
	}
	return found, err
}

// killTurned clears changed mobs, which the cleanup by tag cannot reach and
// which would hold every later fight's result open.
func (d *Director) killTurned(mobs []string) {
	for _, sel := range d.turnedSelectors(mobs) {
		_, _ = d.exec("kill " + sel)
	}
}

// survivors reports whether a count of zero left one of the mobs not dead.
func (d *Director) survivors(objective string, mobs []string) (bool, error) {
	left, err := d.unaccounted(objective)
	if err != nil || left {
		return left, err
	}
	return d.changed(mobs)
}

// resetMarks empties both objectives, so a mob an earlier fight lost cannot
// hold this one's result open.
func (d *Director) resetMarks() error {
	for _, objective := range []string{waveMark, bossMark} {
		// Removing an objective that is not there only answers an error.
		if _, err := d.exec("scoreboard objectives remove " + objective); err != nil {
			return err
		}
		if _, err := d.exec("scoreboard objectives add " + objective + " dummy"); err != nil {
			return err
		}
	}
	return nil
}

func markCommand(selector, objective string) string {
	return "scoreboard players set " + selector + " " + objective + " 1"
}

// unaccounted reports whether a mob on the objective is still not dead. A reply
// that answers neither way is an error: it proves nothing.
func (d *Director) unaccounted(objective string) (bool, error) {
	cmd := "scoreboard players test * " + objective + " 1 1"
	none := anyOf("No "+objective+" score for", "There are no tracked players")
	for try := 1; ; try++ {
		out, err := d.ask(d.exec, cmd, func(out string) bool { return none(out) || strings.Contains(out, "is in range") })
		if err != nil {
			return false, fmt.Errorf("arena: cannot tell whether a mob is left: %w", err)
		}
		if !strings.Contains(out, "is in range") {
			return false, nil
		}
		if try == markTries {
			return true, nil
		}
		d.sleep(time.Second)
	}
}
