package repair_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

func TestCheckNoRunRefusesAShow(t *testing.T) {
	err := repair.CheckNoRun(areaConsole(listing("crew-course-0", "gameops_show")))
	if !errors.Is(err, repair.ErrShowRunning) || !strings.Contains(err.Error(), "show --restore") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "tickingarea remove") {
		t.Fatalf("removing the area does not put a light back: %v", err)
	}
}

// A repair during a show would take its lights out and fill the open lift.
func TestApplyRefusesWhileAShowHoldsTheArena(t *testing.T) {
	for _, reply := range []string{"Score -44 is in range -2147483648 to 2147483647", "Player #oy has no scores recorded"} {
		f := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
			switch {
			case cmd == "list":
				return "There are 0/10 players online:", nil
			case strings.HasPrefix(cmd, "testfor "):
				return "No targets matched selector", nil
			case strings.HasPrefix(cmd, "scoreboard players test show_"):
				return reply, nil
			}
			return "", nil
		}}
		var r repair.Report
		err := repair.Apply(f, repair.Plan{Repairs: []string{"setblock 0 0 0 sand"}}, &r, repair.Options{Sleep: func(time.Duration) {}})
		if !errors.Is(err, repair.ErrShowRunning) {
			t.Fatalf("%q: err = %v", reply, err)
		}
		if f.Count("setblock") != 0 {
			t.Fatalf("%q: repaired anyway", reply)
		}
	}
}
