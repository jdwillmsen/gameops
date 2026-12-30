// Command arenarepair compares the larger Colosseum with what the generator
// planned and restores the cells that differ. It is lab-only.
//
// usage: arenarepair plan  <source> [options]
//
//	arenarepair apply <source> --lab <lab> [--execute] [options]
//	arenarepair snapshot --lab <lab> --out <dir> [options]
//
// <source> is exactly one of
//
//	--world <dir>   a copy of the world's db directory (or its parent)
//	--scan <file>   fill/setblock lines stating what is in the world
//	--lab <lab>     fetch a fresh copy from the server (save hold/resume,
//	                a tar of db; no block is read or written through the console)
//
// <lab> is the compose service of the local lab, or k8s:<namespace>/<pod>.
// A --lab copy can lag the running world, so every command that takes one first
// waits until the arena has been idle for --settle, as the server log tells it,
// and each rescan waits the same after this run's own last block change. It
// refuses the copy, exiting 2, while the server holds a director run's ticking
// areas or a boss entrance's. --settle 0 turns both the wait and that check off. It also exits 2,
// copying and resuming nothing, when another job has world saving paused.
// apply --execute scans again after repairing and runs further passes, up to
// --passes, while cells are still damaged; it exits 1 if any remain. Cells
// that differ only as the arena's mechanisms make them (repair.ExpectedReasons)
// are counted apart and left alone.
//
// plan never writes anything. apply is a dry run until --execute is given, and
// even then refuses while a fight is running or a non-crew player is online.
// Both print a report (text, or one JSON object with --json).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

const (
	defaultLayout    = "minecraft/crew/lab/colosseum/layout.json"
	defaultGenerator = "minecraft/crew/lab/colosseum/colosseum.py"
	defaultCompose   = "minecraft/crew/lab/compose.yaml"
	defaultWorld     = "/data/worlds/crew-lab"
	// colosseumCentreX/Z is the larger arena. The older one at x 0 has no
	// generator plan, and repairing it against this plan would flatten it.
	colosseumCentreX = -300
	colosseumCentreZ = -758
)

// deps are the parts a test replaces.
type deps struct {
	console  func(lab, compose string) (arena.Console, error)
	snapshot func(c arena.Console, lab, compose, worldPath string) repair.Snapshotter
	generate func(generator, outDir string) error
	// world opens a copied db; tests swap in a fixed scan.
	world func(dir string, plan []repair.Op) (repair.Reader, func() error, error)
	// serverLog, now and sleep are what the wait for a settled world runs on.
	serverLog func(lab, compose string) func(context.Context, time.Duration) (string, error)
	now       func() time.Time
	sleep     func(context.Context, time.Duration)
}

func main() {
	// An interrupt cancels the save-query poll and the tar stream; the
	// snapshot still sends save resume before the process exits.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, realDeps())
	stop()
	os.Exit(code)
}

func realDeps() deps {
	return deps{
		console:   newConsole,
		snapshot:  newSnapshotter,
		serverLog: newServerLog,
		now:       time.Now,
		sleep:     pause,
		world: func(dir string, plan []repair.Op) (repair.Reader, func() error, error) {
			w, err := repair.OpenWorld(dir, plan)
			if err != nil {
				return nil, nil, err
			}
			return w, w.Close, nil
		},
		generate: func(generator, outDir string) error {
			out, err := exec.Command("python3", generator, outDir).CombinedOutput()
			if err != nil {
				return fmt.Errorf("generator %s: %w: %s", generator, err, strings.TrimSpace(string(out)))
			}
			return nil
		},
	}
}

const usageText = `usage: arenarepair plan  (--world DIR | --scan FILE | --lab LAB) [--layout F] [--plan-dir D] [--settle 90s] [--json]
       arenarepair apply (--world DIR | --scan FILE | --lab LAB) --lab LAB [--execute] [--crew-names a,b] [--quiet 30s] [--settle 90s] [--json]
       arenarepair snapshot --lab LAB --out DIR [--settle 90s]`

type options struct {
	layout, planDir, generator string
	world, scan, lab, compose  string
	worldPath, keep, out       string
	crew, confirmLab           string
	quiet, loadWait, settle    time.Duration
	passes                     int
	execute, asJSON, commands  bool
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, usageText)
		return 2
	}
	cmd := args[0]
	if cmd != "plan" && cmd != "apply" && cmd != "snapshot" {
		fmt.Fprintln(stderr, usageText)
		return 2
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o options
	fs.StringVar(&o.layout, "layout", defaultLayout, "layout JSON of the larger Colosseum")
	fs.StringVar(&o.planDir, "plan-dir", "", "directory holding the generator's clear.cmds and build.cmds (default: run the generator)")
	fs.StringVar(&o.generator, "generator", defaultGenerator, "generator script run when --plan-dir is empty")
	fs.StringVar(&o.world, "world", "", "copy of the world's db directory, or its parent")
	fs.StringVar(&o.scan, "scan", "", "scan file of fill/setblock lines")
	fs.StringVar(&o.lab, "lab", "", "lab compose service or k8s:<namespace>/<pod>")
	fs.StringVar(&o.confirmLab, "confirm-lab", "", "repeat --lab here to use a target other than the crew lab")
	fs.StringVar(&o.compose, "compose", defaultCompose, "compose file for a docker lab")
	fs.StringVar(&o.worldPath, "world-path", defaultWorld, "world directory inside the server container")
	fs.StringVar(&o.keep, "keep", "", "directory to keep the fetched world copy in (default: a temp dir, removed)")
	fs.StringVar(&o.out, "out", "", "snapshot: directory to write db/ into")
	fs.StringVar(&o.crew, "crew-names", strings.Join(arena.DefaultCrewNames, ","), "players allowed online while repairing")
	fs.DurationVar(&o.quiet, "quiet", repair.DefaultQuiet, "how long no tagged mob must show before repairing")
	fs.DurationVar(&o.loadWait, "load-wait", repair.DefaultLoadWait, "pause after adding ticking areas, before the first fill")
	fs.DurationVar(&o.settle, "settle", repair.DefaultSettle, "how long the arena must have been idle before --lab copies the world, which is also refused while a run's ticking areas are there (0: no wait and no check for a run)")
	fs.BoolVar(&o.execute, "execute", false, "apply: really send the repair (default is a dry run)")
	fs.IntVar(&o.passes, "passes", 3, "apply --execute: most repair passes, each checked by a fresh scan")
	fs.BoolVar(&o.commands, "commands", false, "also print the repair commands (text report only)")
	fs.BoolVar(&o.asJSON, "json", false, "print the report as JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if cmd == "snapshot" {
		return snapshotCmd(ctx, o, stderr, stdout, d)
	}
	if cmd == "plan" && o.execute {
		fmt.Fprintln(stderr, "arenarepair: plan never writes; --execute belongs to apply")
		return 2
	}
	if cmd == "apply" && o.lab == "" {
		fmt.Fprintln(stderr, "arenarepair: apply needs --lab, the server to repair")
		return 2
	}
	if err := checkLab(o); err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return 2
	}
	if cmd == "apply" && o.execute && (o.world != "" || o.scan != "") {
		fmt.Fprintln(stderr, "arenarepair: apply --execute scans the server itself (--lab only); a --world or --scan copy may be stale, use it with plan or a dry run")
		return 2
	}
	sources := 0
	for _, s := range []string{o.world, o.scan} {
		if s != "" {
			sources++
		}
	}
	if sources > 1 || (sources == 1 && cmd == "plan" && o.lab != "") {
		fmt.Fprintln(stderr, "arenarepair: give exactly one of --world, --scan, --lab as the source")
		return 2
	}
	if sources == 0 && o.lab == "" {
		fmt.Fprintln(stderr, "arenarepair: no source: give --world, --scan or --lab")
		return 2
	}
	if err := execute(ctx, cmd, o, stdout, stderr, d); err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return exitCode(err)
	}
	return 0
}

// exitCode is 2 when the server's state turned the command down, 1 when it failed.
func exitCode(err error) int {
	var busy *arena.NotAloneError
	if errors.Is(err, repair.ErrFightActive) || errors.Is(err, repair.ErrRunAreas) ||
		errors.Is(err, repair.ErrSavingHeld) ||
		errors.Is(err, repair.ErrShowRunning) || errors.As(err, &busy) {
		return 2
	}
	return 1
}

func execute(ctx context.Context, cmd string, o options, stdout, stderr io.Writer, d deps) error {
	layout, err := arena.LoadLayout(o.layout)
	if err != nil {
		return err
	}
	if layout.Center.X != colosseumCentreX || layout.Center.Z != colosseumCentreZ {
		return fmt.Errorf("layout %s is centred %d,%d; this tool repairs only the larger Colosseum at %d,%d",
			o.layout, layout.Center.X, layout.Center.Z, colosseumCentreX, colosseumCentreZ)
	}
	plan, err := loadPlan(o, d)
	if err != nil {
		return err
	}

	var console arena.Console
	if o.lab != "" {
		if console, err = d.console(o.lab, o.compose); err != nil {
			return err
		}
	}
	var live repair.Reader
	var scanAt time.Time
	switch {
	case o.scan != "":
		f, err := os.Open(o.scan)
		if err != nil {
			return err
		}
		defer f.Close()
		ops, err := repair.ParseOps(f)
		if err != nil {
			return fmt.Errorf("scan %s: %w", o.scan, err)
		}
		live = repair.OpsReader{Ops: ops}
	default:
		dir := o.world
		if dir == "" {
			if err := settle(ctx, o, console, d, time.Time{}, stderr); err != nil {
				return err
			}
			snap, err := fetchWorld(ctx, o, console, d, stderr)
			if err != nil {
				return err
			}
			dir, scanAt = snap.Dir, snap.At
			if o.keep == "" {
				defer os.RemoveAll(filepath.Dir(dir))
			}
		}
		if dir, err = dbDir(dir); err != nil {
			return err
		}
		w, closeWorld, err := d.world(dir, plan)
		if err != nil {
			return err
		}
		defer closeWorld()
		live = w
	}

	_, p, rep, err := repair.Compute(plan, live, layout)
	if err != nil {
		return err
	}
	rep.ScanAt = scanAt
	if !scanAt.IsZero() && cmd == "apply" && o.execute {
		fmt.Fprintf(stderr, "arenarepair: the scan is from %s; repairing now\n", scanAt.Format(time.RFC3339))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if cmd == "plan" {
		rep.Status = repair.StatusPlanned
		rep.Dry = true
		return printReport(stdout, rep, o, p.Repairs)
	}
	crew := splitNames(o.crew)
	ao := repair.Options{DryRun: !o.execute, Crew: crew, Quiet: o.quiet, LoadWait: o.loadWait, Stop: ctx.Err, Sleep: func(d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}}
	if !o.execute {
		fmt.Fprintln(stderr, "arenarepair: dry run; pass --execute to send the repair")
	}
	var aerr error
	if o.execute {
		aerr = applyAndCheck(ctx, o, console, d, plan, layout, p, &rep, ao, stderr)
	} else {
		aerr = repair.Apply(console, p, &rep, ao)
	}
	if perr := printReport(stdout, rep, o, p.Repairs); perr != nil && aerr == nil {
		aerr = perr
	}
	return aerr
}

// applyAndCheck repairs, scans the world again and repeats while cells are
// still damaged: a command the server accepted is not proof the block stayed.
func applyAndCheck(ctx context.Context, o options, console arena.Console, d deps, plan []repair.Op, layout arena.Layout,
	p repair.Plan, rep *repair.Report, ao repair.Options, stderr io.Writer) error {
	// A save writes the loaded chunks out before their ticking areas go.
	ao.Flush = func() {
		snap, err := fetchWorld(ctx, o, console, d, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "arenarepair: could not save before releasing the chunks: "+err.Error())
			return
		}
		if o.keep == "" {
			os.RemoveAll(filepath.Dir(snap.Dir))
		}
	}
	if err := repair.Apply(console, p, rep, ao); err != nil {
		return err
	}
	var changed time.Time
	if rep.RepairsRun > 0 {
		changed = d.now()
	}
	// Past the first pass the arena has been changed, so a later failure is a
	// partial repair and the report has to say so.
	aborted := func(err error) error {
		rep.Status, rep.Error = repair.StatusAborted, err.Error()
		return err
	}
	for {
		rep.Passes++
		next, after, err := scanServer(ctx, o, console, d, plan, layout, changed, stderr)
		if err != nil {
			return aborted(fmt.Errorf("repaired, but the rescan failed: %w", err))
		}
		rep.After = &after
		if after.Damaged == 0 && after.Unscanned == 0 {
			return nil
		}
		if rep.Passes >= o.passes || after.Damaged == 0 {
			return aborted(fmt.Errorf("%d cells still damaged after %d passes, %d not scanned", after.Damaged, rep.Passes, after.Unscanned))
		}
		again := after
		err = repair.Apply(console, next, &again, ao)
		if again.RepairsRun > 0 {
			changed = d.now()
		}
		rep.Executed += again.Executed
		rep.RepairsRun += again.RepairsRun
		rep.Refused += again.Refused
		if err != nil {
			// The players and fight guards can turn a later pass down.
			return aborted(err)
		}
	}
}

func scanServer(ctx context.Context, o options, console arena.Console, d deps, plan []repair.Op, layout arena.Layout,
	changed time.Time, stderr io.Writer) (repair.Plan, repair.Report, error) {
	if err := settle(ctx, o, console, d, changed, stderr); err != nil {
		return repair.Plan{}, repair.Report{}, err
	}
	snap, err := fetchWorld(ctx, o, console, d, stderr)
	if err != nil {
		return repair.Plan{}, repair.Report{}, err
	}
	if o.keep == "" {
		defer os.RemoveAll(filepath.Dir(snap.Dir))
	}
	dir, err := dbDir(snap.Dir)
	if err != nil {
		return repair.Plan{}, repair.Report{}, err
	}
	w, closeWorld, err := d.world(dir, plan)
	if err != nil {
		return repair.Plan{}, repair.Report{}, err
	}
	defer closeWorld()
	_, p, rep, err := repair.Compute(plan, w, layout)
	rep.ScanAt = snap.At
	return p, rep, err
}

func loadPlan(o options, d deps) ([]repair.Op, error) {
	dir := o.planDir
	if dir == "" {
		tmp, err := os.MkdirTemp("", "arenarepair-plan-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		if err := d.generate(o.generator, tmp); err != nil {
			return nil, err
		}
		dir = tmp
	}
	var all []repair.Op
	for _, name := range []string{"clear.cmds", "build.cmds"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		ops, err := repair.ParseOps(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		all = append(all, ops...)
	}
	return all, nil
}

func fetchWorld(ctx context.Context, o options, c arena.Console, d deps, stderr io.Writer) (repair.Snapshot, error) {
	dest := o.keep
	if dest == "" {
		var err error
		if dest, err = os.MkdirTemp("", "arenarepair-world-"); err != nil {
			return repair.Snapshot{}, err
		}
	} else if err := os.MkdirAll(dest, 0o755); err != nil {
		return repair.Snapshot{}, err
	}
	fmt.Fprintln(stderr, "arenarepair: copying the world db (save hold ... save resume)")
	snap, err := copyWorld(ctx, o, c, d, stderr, dest)
	if err != nil {
		if o.keep == "" {
			os.RemoveAll(dest)
		}
		return repair.Snapshot{}, err
	}
	return snap, nil
}

func copyWorld(ctx context.Context, o options, c arena.Console, d deps, stderr io.Writer, dest string) (repair.Snapshot, error) {
	s := d.snapshot(c, o.lab, o.compose, o.worldPath)
	s.Retrying = func(err error) {
		// On a line of its own, kubectl's exit notice reads as if this command failed.
		fmt.Fprintln(stderr, "arenarepair: retrying the copy: "+strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	return s.Fetch(ctx, dest)
}

const knownLab = arena.KnownLab

func checkLab(o options) error { return arena.CheckLab(o.lab, o.confirmLab) }

// settle waits until a copy of the lab's world can be trusted, or refuses it
// while a director run is in the way. It runs before `save hold`, so saving is
// never held through the wait.
func settle(ctx context.Context, o options, c arena.Console, d deps, changed time.Time, stderr io.Writer) error {
	s := repair.Settler{
		Window: o.settle,
		Log:    d.serverLog(o.lab, o.compose),
		Now:    d.now,
		Sleep:  d.sleep,
		Say:    func(line string) { fmt.Fprintln(stderr, "arenarepair: "+line) },
		Check:  func() error { return repair.CheckNoRun(c) },
	}
	err := s.Wait(ctx, changed)
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("stopped while waiting to copy the world: %w", err)
	}
	return err
}

// pause sleeps for d or until ctx ends.
func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// logArgs asks for what the server logged in the last since. The window is
// applied on the server's side, and every line is stamped by the container
// runtime because the server's own lines do not all carry a time.
func logArgs(lab, compose string, since time.Duration) []string {
	window := fmt.Sprintf("%ds", int(math.Ceil(since.Seconds())))
	if target, ok := strings.CutPrefix(lab, "k8s:"); ok {
		ns, pod, _ := strings.Cut(target, "/")
		return []string{"kubectl", "-n", ns, "logs", pod, "--timestamps", "--since=" + window}
	}
	return []string{"docker", "compose", "-f", compose, "logs", "--no-log-prefix", "--timestamps", "--since", window, lab}
}

// readLog returns the command's stdout alone: kubectl's notices on stderr are
// not log lines.
func readLog(ctx context.Context, argv []string) (string, error) {
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			return "", fmt.Errorf("read server log: %w: %s", err, strings.TrimSpace(string(failed.Stderr)))
		}
		return "", fmt.Errorf("read server log: %w", err)
	}
	return string(out), nil
}

func newServerLog(lab, compose string) func(context.Context, time.Duration) (string, error) {
	return func(ctx context.Context, since time.Duration) (string, error) {
		return readLog(ctx, logArgs(lab, compose, since))
	}
}

// dbDir accepts the db directory itself or the world directory above it.
func dbDir(dir string) (string, error) {
	for _, c := range []string{dir, filepath.Join(dir, "db")} {
		if _, err := os.Stat(filepath.Join(c, "CURRENT")); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("%s holds no LevelDB (no CURRENT file, here or in db/)", dir)
}

func snapshotCmd(ctx context.Context, o options, stderr, stdout io.Writer, d deps) int {
	if o.lab == "" || o.out == "" {
		fmt.Fprintln(stderr, "arenarepair: snapshot needs --lab and --out")
		return 2
	}
	if err := checkLab(o); err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return 2
	}
	c, err := d.console(o.lab, o.compose)
	if err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return 1
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return 1
	}
	if err := settle(ctx, o, c, d, time.Time{}, stderr); err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return exitCode(err)
	}
	snap, err := copyWorld(ctx, o, c, d, stderr, o.out)
	if err != nil {
		fmt.Fprintln(stderr, "arenarepair: "+err.Error())
		return exitCode(err)
	}
	fmt.Fprintln(stdout, snap.Dir)
	return 0
}

func printReport(w io.Writer, rep repair.Report, o options, cmds []string) error {
	if o.asJSON {
		return json.NewEncoder(w).Encode(rep)
	}
	rep.Write(w)
	if o.commands {
		for _, c := range cmds {
			fmt.Fprintln(w, c)
		}
	}
	return nil
}

func newConsole(lab, compose string) (arena.Console, error) { return arena.NewLabConsole(lab, compose) }

func newSnapshotter(c arena.Console, lab, compose, worldPath string) repair.Snapshotter {
	tar := []string{"tar", "-C", worldPath, "-cf", "-", "db"}
	var argv []string
	if target, ok := strings.CutPrefix(lab, "k8s:"); ok {
		ns, pod, _ := strings.Cut(target, "/")
		argv = append([]string{"kubectl", "-n", ns, "exec", pod, "--"}, tar...)
	} else {
		argv = append([]string{"docker", "compose", "-f", compose, "exec", "-T", lab}, tar...)
	}
	return repair.Snapshotter{Console: c, Tar: argv}
}

func splitNames(list string) []string {
	var names []string
	for _, n := range strings.Split(list, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	return names
}
