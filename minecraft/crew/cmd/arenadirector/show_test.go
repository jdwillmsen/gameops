package main

import (
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
)

func TestShowRefusesFWB(t *testing.T) {
	console := fakeLab(t, "")
	for _, lab := range []string{"k8s:jdwillmsen-prd/jdwillmsen-fwb-prd-minecraft-bedrock-0", "fwb"} {
		if code := runCommand(t, func() { show([]string{"--lab", lab, "--layout", layoutFile}) }); code != 1 {
			t.Errorf("%s: exit %d", lab, code)
		}
	}
	if len(console.Cmds) != 0 {
		t.Fatalf("sent %v", console.Cmds)
	}
}

func TestShowRunsAtTheGivenOrigin(t *testing.T) {
	console := showLab(t)
	runCommand(t, func() {
		show([]string{"--lab", "lab", "--layout", layoutFile, "--origin", "440,-44,0"})
	})
	if console.Count("structure save gameops:show_l0 492 -44 0 492 -44 0") != 1 {
		t.Fatalf("lights not at the origin:\n%s", strings.Join(console.Cmds, "\n"))
	}
	if console.Count("iron_bars") != 0 {
		t.Fatal("the lift ran without --lift")
	}
}

func TestShowDefaultsToTheLayoutsFloor(t *testing.T) {
	console := showLab(t)
	runCommand(t, func() { show([]string{"--lab", "lab", "--layout", layoutFile}) })
	if console.Count("structure save gameops:show_l0 -248 63 -758 -248 63 -758") != 1 {
		t.Fatalf("lights not at the layout's centre:\n%s", strings.Join(console.Cmds, "\n"))
	}
}

func TestShowRejectsABadOrigin(t *testing.T) {
	console := showLab(t)
	for _, origin := range []string{"440,0", "a,b,c", "1,2,3,4"} {
		if code := runCommand(t, func() {
			show([]string{"--lab", "lab", "--layout", layoutFile, "--origin", origin})
		}); code != 1 {
			t.Errorf("%q: exit %d", origin, code)
		}
	}
	if len(console.Cmds) != 0 {
		t.Fatalf("sent %v", console.Cmds)
	}
}

func TestShowLiftRefusesDuringAFight(t *testing.T) {
	console := showLab(t)
	answer := console.Respond
	console.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[tag=arena_") {
			return "Found Ravager", nil
		}
		return answer(cmd)
	}
	if code := runCommand(t, func() { show([]string{"--lab", "lab", "--layout", layoutFile, "--lift"}) }); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if console.Count("fill") != 0 || console.Count("structure") != 0 {
		t.Fatalf("changed blocks:\n%s", strings.Join(console.Cmds, "\n"))
	}
}

// showLab is a lab that only answers enough for a show to stop early: the
// show's own behaviour is tested with the arena package's fake world.
func showLab(t *testing.T) *arena.FakeConsole {
	t.Helper()
	console := fakeLab(t, "")
	showSleep = func(time.Duration) {}
	t.Cleanup(func() { showSleep = nil })
	console.Respond = func(cmd string) (string, error) {
		var out []string
		for _, line := range strings.Split(cmd, "\n") {
			f := strings.Fields(line)
			switch {
			case strings.HasPrefix(line, "scoreboard objectives add"):
				out = append(out, "Added new objective 'gameops_show' successfully")
			case strings.HasPrefix(line, "scoreboard objectives remove"):
				out = append(out, "Removed objective 'gameops_show' successfully")
			case strings.HasPrefix(line, "time query"):
				out = append(out, "Gametime is 100")
			case strings.HasPrefix(line, "structure save"):
				out = append(out, "Saved a structure with name "+f[2])
			case strings.HasPrefix(line, "structure delete"):
				out = append(out, "Structure "+f[2]+" deleted.")
			case strings.HasPrefix(line, "structure load"):
				out = append(out, "Loaded a structure of name "+f[2])
			case strings.HasPrefix(line, "testfor "):
				out = append(out, "No targets matched selector")
			}
		}
		return strings.Join(out, "\n"), nil
	}
	return console
}
