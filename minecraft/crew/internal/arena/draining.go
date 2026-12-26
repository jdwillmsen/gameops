package arena

import (
	"fmt"
	"slices"
	"strings"
)

// drainingTag is what the lab's kit pack puts on a unit being taken out of
// service. Its items are on their way to a chest, so a match neither picks it
// nor touches it.
const drainingTag = "crew_draining"

// fighter selects a unit by name, unless it is draining.
func fighter(name string) string {
	return fmt.Sprintf("@a[name=%q,tag=!%s]", name, drainingTag)
}

// anyState selects a unit whether or not it is draining, for bringing one
// home: left where a test took it, it could not reach its return chests.
func anyState(name string) string { return fmt.Sprintf("@a[name=%q]", name) }

// refuseDraining fails when any of the names is a unit that is draining.
func refuseDraining(c Console, names []string) error {
	out, err := ExecPatiently(c, "testfor @a[tag="+drainingTag+"]")
	if err != nil && !strings.Contains(err.Error(), "No targets matched") {
		return fmt.Errorf("arena: could not check for draining units: %w", err)
	}
	// The server's console puts a log prefix ahead of its answer.
	for _, line := range strings.Split(out, "\n") {
		_, found, ok := strings.Cut(line, "Found ")
		if !ok {
			continue
		}
		for _, name := range strings.Split(found, ",") {
			if name = strings.TrimSpace(name); slices.Contains(names, name) {
				return fmt.Errorf("arena: %s is draining and cannot fight", name)
			}
		}
	}
	return nil
}
