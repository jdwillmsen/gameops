package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
)

// showSleep is replaceable so tests need not sit through a show; nil waits for
// real and ends early on a stop request.
var showSleep func(time.Duration)

// kubeContext is replaceable so tests need no kubectl.
var kubeContext = func() (string, error) {
	out, err := exec.Command("kubectl", "config", "current-context").Output()
	return string(out), err
}

// show runs the entrance with no fight, or puts back one that was cut short.
// Unlike the fights it also takes the proving grounds, and does not ask to be
// alone: it is there to be watched.
func show(args []string) { entrance("show", args) }

// pit opens the floor pit once with no fight, on the same servers as show,
// whose --restore also shuts a pit left open.
func pit(args []string) { entrance("pit", args) }

func entrance(name string, args []string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	t := common(fs)
	layoutPath := fs.String("layout", "", "layout JSON, for the arena's floor centre")
	originFlag := fs.String("origin", "", "x,y,z of the floor block in the arena's centre, where it stands elsewhere than the layout says")
	lift, restore, force := new(bool), new(bool), new(bool)
	if name == "show" {
		lift = fs.Bool("lift", false, "also run the lift, empty")
		restore = fs.Bool("restore", false, "put back the blocks of an interrupted show or pit and release its lock")
		force = fs.Bool("force", false, "with --restore: take over a lock that looks young; only with no director running")
	}
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if err := arena.ValidateShowTarget(*t.lab, *t.compose); err != nil {
		fail("arenadirector: " + err.Error())
		return
	}
	if strings.HasPrefix(*t.lab, "k8s:") {
		current, err := kubeContext()
		if err != nil {
			fail("arenadirector: read the kube context: " + err.Error())
		}
		if err := arena.ValidateLabContext(*t.lab, current); err != nil {
			fail("arenadirector: " + err.Error())
		}
	}
	origin, err := showOrigin(*originFlag, *layoutPath)
	if err != nil {
		fail("arenadirector: " + err.Error())
	}
	console, err := newConsole(*t.lab, *t.compose)
	if err != nil {
		fail("arenadirector: " + err.Error())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	context.AfterFunc(ctx, stop)
	e := &arena.Entrance{Console: console, Origin: origin, Lights: true, Lift: *lift, Out: os.Stderr, Context: ctx, Sleep: showSleep, Force: *force}
	if *restore {
		if err := e.Restore(); err != nil {
			fail("arenadirector: " + err.Error())
		}
		fmt.Fprintln(os.Stdout, `{"restored":true}`)
		return
	}
	if *lift || name == "pit" {
		for _, cmd := range arena.FightCommands() {
			out, err := console.Exec(cmd)
			if err != nil {
				fail("arenadirector: " + err.Error())
			}
			if !strings.Contains(out, "No targets matched") {
				fail("arenadirector: a fight may be running, so the floor stays shut: " + strings.TrimSpace(out))
			}
		}
	}
	play := func() error { return e.Play(nil) }
	if name == "pit" {
		play = e.Pit
	}
	if err := play(); err != nil {
		fail("arenadirector: " + err.Error())
	}
	fmt.Fprintf(os.Stdout, "{%q:true}\n", name)
}

func showOrigin(flagValue, layoutPath string) (arena.Point, error) {
	if flagValue != "" {
		parts := strings.Split(flagValue, ",")
		var n [3]int
		if len(parts) != len(n) {
			return arena.Point{}, fmt.Errorf("--origin %q is not x,y,z", flagValue)
		}
		for i, p := range parts {
			v, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil {
				return arena.Point{}, fmt.Errorf("--origin %q is not x,y,z", flagValue)
			}
			n[i] = v
		}
		return arena.Point{X: n[0], Y: n[1], Z: n[2]}, nil
	}
	if layoutPath == "" {
		return arena.Point{}, fmt.Errorf("show needs --origin or --layout")
	}
	layout, err := arena.LoadLayout(layoutPath)
	if err != nil {
		return arena.Point{}, err
	}
	return layout.Origin(), nil
}
