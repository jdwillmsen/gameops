package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

// lagLab is a lab with a clock: what its console was sent and when, whether
// saving is held, and every wait for the world to settle.
type lagLab struct {
	t       *testing.T
	console *arena.FakeConsole
	clock   time.Time
	sent    []sentCmd
	held    bool
	ended   time.Time // when an arena run ended; zero for a quiet arena
	logErr  error
	reads   int
	runs    []string // a director run's ticking areas the server holds
	listErr error
	waits   []time.Duration
	during  func() // runs inside each wait
}

type sentCmd struct {
	cmd string
	at  time.Time
}

func newLagLab(t *testing.T) *lagLab {
	l := &lagLab{t: t, console: &arena.FakeConsole{}, clock: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	idle(l.console)
	base := l.console.Respond
	l.console.Respond = func(cmd string) (string, error) {
		l.sent = append(l.sent, sentCmd{cmd, l.clock})
		switch cmd {
		case "save hold":
			l.held = true
		case "save resume":
			l.held = false
		}
		if reply, ok := areaReply(cmd, l.runs...); ok {
			return reply, l.listErr
		}
		return base(cmd)
	}
	return l
}

func (l *lagLab) wire(d deps) deps {
	d.now = func() time.Time { return l.clock }
	d.sleep = func(_ context.Context, wait time.Duration) {
		if l.held {
			l.t.Error("saving was held during a wait")
		}
		l.waits = append(l.waits, wait)
		l.clock = l.clock.Add(wait)
		if l.during != nil {
			l.during()
		}
	}
	d.serverLog = func(string, string) func(context.Context, time.Duration) (string, error) {
		return func(_ context.Context, since time.Duration) (string, error) {
			l.reads++
			if l.logErr != nil || l.ended.IsZero() || l.clock.Sub(l.ended) >= since {
				return "", l.logErr
			}
			return l.ended.Format(time.RFC3339Nano) + " Removed ticking area(s)\n", nil
		}
	}
	return d
}

func TestCopiesFromTheLabWaitForTheArenaToSettle(t *testing.T) {
	planDir, scan := fixture(t)
	common := []string{"--lab", "lab", "--layout", layout, "--plan-dir", planDir}
	for name, args := range map[string][]string{
		"plan":     append([]string{"plan", "--json"}, common...),
		"apply":    append([]string{"apply", "--json"}, common...),
		"snapshot": {"snapshot", "--lab", "lab", "--out", t.TempDir()},
	} {
		l := newLagLab(t)
		l.ended = l.clock.Add(-30 * time.Second)
		start := l.clock
		var out, errb bytes.Buffer
		if code := run(context.Background(), args, &out, &errb, l.wire(liveDeps(t, l.console, scan))); code != 0 {
			t.Fatalf("%s: exit %d: %s", name, code, errb.String())
		}
		held := slices.IndexFunc(l.sent, func(s sentCmd) bool { return s.cmd == "save hold" })
		if held < 0 || l.sent[held].at.Sub(start) != 60*time.Second {
			t.Errorf("%s: waited %v before the copy: %v", name, l.waits, l.sent)
		}
		if got := errb.String(); strings.Count(got, "waiting 1m0s before copying the world") != 1 {
			t.Errorf("%s: stderr %q", name, got)
		}
		if name == "snapshot" {
			if strings.Count(out.String(), "\n") != 1 {
				t.Errorf("%s: stdout %q", name, out.String())
			}
		} else if err := json.Unmarshal(out.Bytes(), &repair.Report{}); err != nil {
			t.Errorf("%s: stdout is not the report alone: %v: %s", name, err, out.String())
		}
	}
}

func TestEveryRescanWaitsAfterTheLastRepair(t *testing.T) {
	planDir, scan := fixture(t)
	for name, unreadable := range map[string]error{"a quiet log": nil, "an unreadable log": errors.New("forbidden")} {
		l := newLagLab(t)
		l.logErr = unreadable
		var out, errb bytes.Buffer
		code := run(context.Background(), []string{"apply", "--execute", "--quiet", "1ms", "--load-wait", "1ms", "--lab", "lab", "--layout", layout, "--plan-dir", planDir}, &out, &errb, l.wire(healingDeps(t, l.console, planDir, scan, 3)))
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", name, code, errb.String())
		}
		var changed time.Time
		var released bool
		var flushes, rescans int
		for _, s := range l.sent {
			switch {
			case strings.HasPrefix(s.cmd, "fill "), strings.HasPrefix(s.cmd, "setblock "):
				changed, released = s.at, false
			case strings.HasPrefix(s.cmd, "tickingarea remove crew-repair-"):
				released = true
			case s.cmd != "save hold" || changed.IsZero():
			case !released:
				flushes++
				if !s.at.Equal(changed) {
					t.Errorf("%s: the save before release waited %s", name, s.at.Sub(changed))
				}
			default:
				rescans++
				if got := s.at.Sub(changed); got < repair.DefaultSettle {
					t.Errorf("%s: rescan %d copied %s after the last repair", name, rescans, got)
				}
			}
		}
		if flushes != 2 || rescans != 2 {
			t.Errorf("%s: %d saves and %d rescans: %v", name, flushes, rescans, l.sent)
		}
		if unreadable == nil && !strings.Contains(errb.String(), "this run changed blocks") {
			t.Errorf("%s: stderr %s", name, errb.String())
		}
		if unreadable != nil && !strings.Contains(errb.String(), "cannot read the server log (forbidden)") {
			t.Errorf("%s: stderr %s", name, errb.String())
		}
	}
}

func TestSettleZeroTurnsTheWaitOff(t *testing.T) {
	planDir, scan := fixture(t)
	l := newLagLab(t)
	l.ended = l.clock
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"apply", "--execute", "--settle", "0", "--quiet", "1ms", "--load-wait", "1ms", "--lab", "lab", "--layout", layout, "--plan-dir", planDir}, &out, &errb, l.wire(healingDeps(t, l.console, planDir, scan, 2)))
	if code != 0 || l.reads != 0 || len(l.waits) != 0 {
		t.Errorf("exit %d, %d log reads, waits %v: %s", code, l.reads, l.waits, errb.String())
	}
}

func TestOtherSourcesDoNotWait(t *testing.T) {
	planDir, scan := fixture(t)
	world := t.TempDir()
	if err := os.WriteFile(filepath.Join(world, "CURRENT"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"plan", "--scan", scan},
		{"plan", "--world", world},
		{"apply", "--lab", "lab", "--scan", scan},
		{"apply", "--lab", "lab", "--world", world},
	} {
		l := newLagLab(t)
		l.ended = l.clock
		var out, errb bytes.Buffer
		code := run(context.Background(), append(args, "--layout", layout, "--plan-dir", planDir), &out, &errb, l.wire(liveDeps(t, l.console, scan)))
		if code != 0 || l.reads != 0 || len(l.waits) != 0 {
			t.Errorf("%v: exit %d, %d log reads, waits %v: %s", args, code, l.reads, l.waits, errb.String())
		}
	}
}

func TestInterruptingTheWaitStopsBeforeAnyHold(t *testing.T) {
	planDir, scan := fixture(t)
	for name, args := range map[string][]string{
		"plan":     {"plan", "--lab", "lab", "--layout", layout, "--plan-dir", planDir},
		"snapshot": {"snapshot", "--lab", "lab", "--out", t.TempDir()},
	} {
		l := newLagLab(t)
		l.ended = l.clock
		ctx, cancel := context.WithCancel(context.Background())
		l.during = cancel
		var out, errb bytes.Buffer
		code := run(ctx, args, &out, &errb, l.wire(liveDeps(t, l.console, scan)))
		if code != 1 || l.console.Count("save") != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "stopped while waiting to copy the world") {
			t.Errorf("%s: exit %d, commands %v, stdout %q, stderr %q", name, code, l.sent, out.String(), errb.String())
		}
	}
}

func TestInterruptingTheRescanWaitReportsAPartialRepair(t *testing.T) {
	planDir, scan := fixture(t)
	l := newLagLab(t)
	ctx, cancel := context.WithCancel(context.Background())
	l.during = cancel
	var out, errb bytes.Buffer
	code := run(ctx, []string{"apply", "--execute", "--json", "--quiet", "1ms", "--load-wait", "1ms", "--lab", "lab", "--layout", layout, "--plan-dir", planDir}, &out, &errb, l.wire(healingDeps(t, l.console, planDir, scan, 2)))
	var rep repair.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	// The first scan and the save before release; no rescan.
	if code != 1 || rep.Status != repair.StatusAborted || l.console.Count("save hold") != 2 || l.held {
		t.Errorf("exit %d, report %+v, commands %v (%s)", code, rep, l.sent, errb.String())
	}
}

// copying is one of each command that copies the lab's world.
func copying(t *testing.T, planDir string) map[string][]string {
	common := []string{"--lab", "lab", "--layout", layout, "--plan-dir", planDir}
	return map[string][]string{
		"plan":     append([]string{"plan"}, common...),
		"apply":    append([]string{"apply", "--execute", "--quiet", "1ms", "--load-wait", "1ms"}, common...),
		"snapshot": {"snapshot", "--lab", "lab", "--out", t.TempDir()},
	}
}

func TestNoCopyIsTakenWhileARunsAreasAreThere(t *testing.T) {
	planDir, scan := fixture(t)
	for name, args := range copying(t, planDir) {
		l := newLagLab(t)
		// A long run: its areas are still listed and the log is quiet.
		l.runs = []string{"crew-arena-run-0"}
		var out, errb bytes.Buffer
		code := run(context.Background(), args, &out, &errb, l.wire(liveDeps(t, l.console, scan)))
		if code != 2 || out.Len() != 0 || len(l.waits) != 0 || l.console.Count("save") != 0 || l.console.Count("fill") != 0 {
			t.Errorf("%s: exit %d, waits %v, commands %v, stdout %q", name, code, l.waits, l.sent, out.String())
		}
		if got := errb.String(); !strings.Contains(got, "under way, or was killed") || !strings.Contains(got, "(crew-arena-run-0)") {
			t.Errorf("%s: stderr %q", name, got)
		}
	}
}

func TestARunThatStartsDuringTheWaitStopsTheCopy(t *testing.T) {
	planDir, scan := fixture(t)
	for name, args := range copying(t, planDir) {
		l := newLagLab(t)
		l.ended = l.clock.Add(-30 * time.Second)
		l.during = func() { l.runs = []string{"crew-arena-run-1"} }
		var out, errb bytes.Buffer
		code := run(context.Background(), args, &out, &errb, l.wire(liveDeps(t, l.console, scan)))
		if code != 2 || len(l.waits) != 1 || l.console.Count("save") != 0 || !strings.Contains(errb.String(), "(crew-arena-run-1)") {
			t.Errorf("%s: exit %d, waits %v, commands %v: %s", name, code, l.waits, l.sent, errb.String())
		}
	}
}

func TestNoCopyIsTakenWhenTheAreasCannotBeListed(t *testing.T) {
	planDir, scan := fixture(t)
	for name, args := range copying(t, planDir) {
		l := newLagLab(t)
		l.listErr = errors.New("exec refused")
		var out, errb bytes.Buffer
		code := run(context.Background(), args, &out, &errb, l.wire(liveDeps(t, l.console, scan)))
		if code != 1 || l.console.Count("save") != 0 || !strings.Contains(errb.String(), "cannot tell whether an arena run is under way") || !strings.Contains(errb.String(), "exec refused") {
			t.Errorf("%s: exit %d, commands %v: %s", name, code, l.sent, errb.String())
		}
	}
}

func TestSettleZeroDoesNotLookForARun(t *testing.T) {
	planDir, scan := fixture(t)
	l := newLagLab(t)
	l.runs = []string{"crew-arena-run-0"}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"plan", "--settle", "0", "--lab", "lab", "--layout", layout, "--plan-dir", planDir}, &out, &errb, l.wire(liveDeps(t, l.console, scan)))
	if code != 0 || l.console.Count("tickingarea") != 0 {
		t.Errorf("exit %d, commands %v: %s", code, l.sent, errb.String())
	}
}

func TestTheHelpSaysSettleZeroSkipsTheRunCheck(t *testing.T) {
	var errb bytes.Buffer
	run(context.Background(), []string{"plan", "-h"}, &bytes.Buffer{}, &errb, fakeDeps(&arena.FakeConsole{}))
	if got := errb.String(); !strings.Contains(got, "0: no wait and no check for a run") {
		t.Errorf("help: %s", got)
	}
}

// The repair is in by then, so it stays, unchecked, and nothing is left held.
func TestARunThatStartsDuringARepairStopsTheRescan(t *testing.T) {
	planDir, scan := fixture(t)
	l := newLagLab(t)
	l.during = func() { l.runs = []string{"crew-arena-run-0"} }
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"apply", "--execute", "--json", "--quiet", "1ms", "--load-wait", "1ms", "--lab", "lab", "--layout", layout, "--plan-dir", planDir}, &out, &errb, l.wire(healingDeps(t, l.console, planDir, scan, 2)))
	var rep repair.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if code != 2 || rep.Status != repair.StatusAborted || rep.RepairsRun == 0 || rep.After != nil || !strings.Contains(rep.Error, "(crew-arena-run-0)") {
		t.Errorf("exit %d, report %+v (%s)", code, rep, errb.String())
	}
	added, removed := l.console.Count("tickingarea add"), l.console.Count("tickingarea remove crew-repair-")
	// The first scan and the save before release; no rescan.
	if l.console.Count("save hold") != 2 || l.console.Count("save resume") != 2 || l.held || added == 0 || removed < added {
		t.Errorf("commands %v", l.sent)
	}
}

func TestServerLogIsAskedForWithTimesAndAWindow(t *testing.T) {
	for lab, want := range map[string]string{
		"k8s:ns/pod-0": "kubectl -n ns logs pod-0 --timestamps --since=90s",
		"lab":          "docker compose -f c.yaml logs --no-log-prefix --timestamps --since 90s lab",
	} {
		if got := strings.Join(logArgs(lab, "c.yaml", 90*time.Second), " "); got != want {
			t.Errorf("%s: %s, want %s", lab, got, want)
		}
	}
}

func TestReadingTheLogKeepsNoticesOutOfIt(t *testing.T) {
	got, err := readLog(context.Background(), []string{"sh", "-c", "echo a line; echo Defaulted container server >&2"})
	if err != nil || got != "a line\n" {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := readLog(context.Background(), []string{"sh", "-c", "echo pods is forbidden >&2; exit 1"}); err == nil || !strings.Contains(err.Error(), "pods is forbidden") {
		t.Errorf("err %v", err)
	}
}
