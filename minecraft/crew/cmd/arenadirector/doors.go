package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair/colosseum"
)

// doors opens and shuts what the arena has instead of levers.
func doors(args []string) { server("doors", args) }

// stop is the emergency stop: it ends a show, also one whose director died,
// and leaves the doors as the arena is built.
func stop(args []string) { server("stop", args) }

// server runs the commands that change the standing arena without a fight, on
// the same targets as show.
func server(name string, args []string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	t := common(fs)
	layoutPath := fs.String("layout", "", "layout JSON (default: the built Colosseum's)")
	originFlag := fs.String("origin", "", "x,y,z of the floor block in the arena's centre, where it stands elsewhere than the layout says")
	open, shut := new(string), new(string)
	if name == "doors" {
		open = fs.String("open", "", "door, group or all to open")
		shut = fs.String("close", "", "door, group or all to shut")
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
	if name == "doors" && (*open == "") == (*shut == "") {
		fail("arenadirector: doors needs --open <name> or --close <name>")
	}
	var layout arena.Layout
	var err error
	if *layoutPath == "" {
		layout, err = colosseum.Layout()
	} else {
		layout, err = arena.LoadLayout(*layoutPath)
	}
	if err != nil {
		fail("arenadirector: " + err.Error())
	}
	origin := layout.Origin()
	if *originFlag != "" {
		if origin, err = showOrigin(*originFlag, ""); err != nil {
			fail("arenadirector: " + err.Error())
		}
	}
	console, err := newConsole(*t.lab, *t.compose)
	if err != nil {
		fail("arenadirector: " + err.Error())
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	context.AfterFunc(ctx, cancel)
	e := &arena.Entrance{Console: console, Origin: origin, Out: os.Stderr, Context: ctx, Sleep: showSleep}
	switch {
	case name == "stop":
		err = e.Stop(layout.Doors)
	case *open != "":
		err = e.Doors(layout.Doors, *open, true)
	default:
		err = e.Doors(layout.Doors, *shut, false)
	}
	if err != nil {
		fail("arenadirector: " + err.Error())
	}
	fmt.Fprintf(os.Stdout, "{%q:true}\n", name)
}
