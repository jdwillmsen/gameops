package arena

import (
	"fmt"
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
