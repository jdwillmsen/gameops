package repair

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
)

// ErrRunAreas means the server holds the ticking areas a director run adds.
// The run is under way, or was killed before it could remove them, so waiting
// is no answer.
var ErrRunAreas = errors.New("repair: an arena run is under way, or was killed and left its ticking areas")

// ErrShowRunning means a boss entrance holds the arena: a repair now would
// take its lights out and fill the open lift.
var ErrShowRunning = errors.New("repair: a show is running, or one was interrupted: put its blocks back with `arenadirector show --restore`")

// runAreaName is how the director names its areas.
var runAreaName = regexp.MustCompile(`crew-arena-run-\d+`)

// areasFooter closes a listing that has areas in it.
var areasFooter = regexp.MustCompile(`\d+/\d+ ticking areas in use`)

const (
	listAreas   = "tickingarea list all-dimensions"
	areasHeader = "List of all ticking areas in all dimensions"
	noAreasLine = "No ticking areas exist in any dimension"
	// areaListTries bounds how often the list is asked for again, when the
	// reply is logged late or in pieces.
	areaListTries = 5
)

// CheckNoRun returns ErrRunAreas, naming them, while a director run's ticking
// areas are in the world. A list it cannot read or make sense of is an error
// too, never an answer of no run.
func CheckNoRun(c arena.Console) error {
	// A removal prints an area in the same form a listing does, and the log
	// may still hold someone else's listing. Removing an area that cannot
	// exist changes nothing and prints its name, which marks where the replies
	// to this call begin.
	probe := fmt.Sprintf("arenarepair-probe-%d", time.Now().UnixNano())
	var log strings.Builder
	read := func(cmd string) error {
		out, err := c.Exec(cmd)
		if err != nil {
			return fmt.Errorf("repair: cannot tell whether an arena run is under way: %w", err)
		}
		log.WriteString(out + "\n")
		return nil
	}
	if err := read("tickingarea remove " + probe); err != nil {
		return err
	}
	for range areaListTries {
		if err := read(listAreas); err != nil {
			return err
		}
		_, replies, marked := strings.Cut(log.String(), probe)
		if !marked {
			continue
		}
		_, listed, headed := strings.Cut(replies, areasHeader)
		if strings.Contains(listed, "- "+arena.ShowArea+":") {
			return ErrShowRunning
		}
		if runs := runAreaName.FindAllString(listed, -1); runs != nil {
			slices.Sort(runs)
			return fmt.Errorf("%w (%s); if nothing is running, remove each with `tickingarea remove <name>`",
				ErrRunAreas, strings.Join(slices.Compact(runs), ", "))
		}
		if headed && areasFooter.MatchString(listed) || !headed && strings.Contains(replies, noAreasLine) {
			return nil
		}
	}
	return fmt.Errorf("repair: cannot tell whether an arena run is under way: no complete reply to %q, last read %.200q",
		listAreas, strings.TrimSpace(log.String()))
}
