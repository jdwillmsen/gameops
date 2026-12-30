package main

import (
	"flag"
	"io"
	"strconv"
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
	scores, locked := map[string]string{}, false
	console.Respond = func(cmd string) (string, error) {
		var out []string
		for _, line := range strings.Split(cmd, "\n") {
			// Every condition is taken as met: ownership is the arena package's.
			chain := strings.HasSuffix(line, " run scoreboard players add show_ok gameops_show 1")
			if strings.HasPrefix(line, "execute ") {
				_, line, _ = strings.Cut(line, " run ")
			}
			f := strings.Fields(line)
			switch {
			case chain:
				n, _ := strconv.Atoi(scores["show_ok"])
				scores["show_ok"] = strconv.Itoa(n + 1)
			case strings.HasPrefix(line, "scoreboard objectives add"):
				locked = true
			case strings.HasPrefix(line, "scoreboard objectives remove"):
				locked, scores = false, map[string]string{}
				out = append(out, "Removed objective 'gameops_show' successfully")
			case strings.HasPrefix(line, "scoreboard players set"):
				scores[f[3]] = f[5]
			case strings.HasPrefix(line, "scoreboard players test show_"):
				switch v, ok := scores[f[3]]; {
				case !locked:
					out = append(out, "No objective was found by the name 'gameops_show'")
				case ok:
					out = append(out, "Score "+v+" is in range")
				default:
					out = append(out, "Player "+f[3]+" has no scores recorded")
				}
			case strings.HasPrefix(line, "time query"):
				out = append(out, "Gametime is 100")
			case line == "save query":
				out = append(out, "Data saved. Files are now ready to be copied.")
			case line == "save resume":
				out = append(out, "Changes to the world are resumed.")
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

func TestShowRefusesAnotherKubeContext(t *testing.T) {
	console := showLab(t)
	prev := kubeContext
	kubeContext = func() (string, error) { return "somewhere-else\n", nil }
	t.Cleanup(func() { kubeContext = prev })
	lab := "k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0"
	if code := runCommand(t, func() { show([]string{"--lab", lab, "--layout", layoutFile}) }); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if len(console.Cmds) != 0 {
		t.Fatalf("sent %v", console.Cmds)
	}
}

// The proving grounds takes a show to watch, never a fight.
func TestFightsRefuseTheProvingGrounds(t *testing.T) {
	console := fakeLab(t, "There are 0/10 players online:")
	lab := "k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0"
	for name, fight := range map[string]func(){
		"boss": func() { boss([]string{"--lab", lab, "--layout", layoutFile, "--mob", "ravager", "--lift"}) },
		"run":  func() { run([]string{"--lab", lab, "--layout", layoutFile, "--show"}) },
	} {
		if code := runCommand(t, fight); code != 1 {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	if len(console.Cmds) != 0 {
		t.Fatalf("sent %v", console.Cmds)
	}
}

func TestPitCommand(t *testing.T) {
	console := showLab(t)
	if code := runCommand(t, func() { pit([]string{"--lab", "fwb", "--layout", layoutFile}) }); code != 1 || len(console.Cmds) != 0 {
		t.Fatalf("FWB: exit %d, sent %v", code, console.Cmds)
	}
	if code := runCommand(t, func() { pit([]string{"--lab", "lab", "--layout", layoutFile, "--origin", "440,-44,0"}) }); code != -1 {
		t.Fatalf("exit %d", code)
	}
	if console.Count("structure save gameops:show_pit 438 -46 18") != 1 || console.Count("show_l0") != 0 {
		t.Fatalf("not the pit alone:\n%s", strings.Join(console.Cmds, "\n"))
	}
}

func TestPitRefusesDuringAFight(t *testing.T) {
	console := showLab(t)
	answer := console.Respond
	console.Respond = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "testfor @e[tag=arena_") {
			return "Found Ravager", nil
		}
		return answer(cmd)
	}
	if code := runCommand(t, func() { pit([]string{"--lab", "lab", "--layout", layoutFile}) }); code != 1 || console.Count("structure") != 0 {
		t.Fatalf("exit %d:\n%s", code, strings.Join(console.Cmds, "\n"))
	}
}

func TestPitFlag(t *testing.T) {
	for args, want := range map[string]arena.PitMode{
		"": arena.PitOff, "--pit": arena.PitLeftovers, "--pit=leftovers": arena.PitLeftovers,
		"--pit=true": arena.PitLeftovers, "--pit=always": arena.PitAlways, "--pit=false": arena.PitOff,
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		mode := pitMode(fs)
		if err := fs.Parse(strings.Fields(args)); err != nil || *mode != want {
			t.Errorf("%q: %v, %v", args, *mode, err)
		}
	}
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pitMode(fs)
	if fs.Parse([]string{"--pit=sometimes"}) == nil {
		t.Error("an unknown value was taken")
	}
}
