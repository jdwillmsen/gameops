// Command chunkfill copies listed chunks from one copy of a Bedrock world into
// another, offline: plan the changes, apply them as one new LevelDB log, verify
// every key, and undo those chunks alone if need be.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
)

const usage = `usage: chunkfill <command> -dst DB [flags]
  fingerprint -dst DB -list FILE                 print the list with each target chunk's fingerprint
  plan        -src DB -dst DB -list FILE -out P  write the changes, change nothing
  apply       -dst DB -plan P -server-stopped    add the changes as a new log
  verify      -before DB -dst DB -plan P         every key and value: only the plan differs
  compare     -src DB -dst DB -list FILE         listed chunks: identical, differing, absent
  undo        -dst DB -plan P -server-stopped    put the listed chunks back as before the plan
list lines: dim chunkX chunkZ fill|repair|replace [fingerprint]
repair and replace need the fingerprint`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "chunkfill:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	src := fs.String("src", "", "source world db directory")
	dst := fs.String("dst", "", "target world db directory")
	before := fs.String("before", "", "untouched copy of the target, for verify")
	listPath := fs.String("list", "", "chunk list")
	planPath := fs.String("plan", "", "plan file")
	out := fs.String("out", "", "plan file to write")
	stopped := fs.Bool("server-stopped", false, "confirm the server using the target is stopped")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	var list []entry
	if *listPath != "" {
		f, err := os.Open(*listPath)
		if err != nil {
			return err
		}
		defer f.Close()
		if list, err = readList(f); err != nil {
			return err
		}
	}
	report := func(m map[string]int) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Printf("  %s: %d\n", k, m[k])
		}
	}
	switch args[0] {
	case "fingerprint":
		w, err := openWorld(*dst)
		if err != nil {
			return err
		}
		defer w.close()
		want := map[chunk]bool{}
		for _, e := range list {
			want[e.Chunk] = true
		}
		have, err := load(w, want)
		if err != nil {
			return err
		}
		for _, e := range list {
			got, err := pin(w, e.Chunk, have[e.Chunk])
			if err != nil {
				return err
			}
			fmt.Println(e.Chunk, e.Mode, got)
		}
	case "plan":
		s, err := openWorld(*src)
		if err != nil {
			return err
		}
		defer s.close()
		d, err := openWorld(*dst)
		if err != nil {
			return err
		}
		defer d.close()
		p, err := build(s, d, list)
		if err != nil {
			return err
		}
		fmt.Printf("plan: %d keys change\n", len(p.Ops))
		report(p.Report)
		return writePlan(*out, p)
	case "apply", "undo", "verify":
		p, err := readPlan(*planPath)
		if err != nil {
			return err
		}
		switch args[0] {
		case "apply":
			path, err := apply(*dst, p, *stopped)
			if err != nil {
				return err
			}
			fmt.Printf("applied %d changes in %s\n", len(p.Ops), path)
		case "undo":
			path, r, err := undo(*dst, p, *stopped)
			if err != nil {
				return err
			}
			fmt.Printf("undo written to %q\n", path)
			report(r)
		default:
			d, notes, err := verify(*before, *dst, p)
			if err != nil {
				return err
			}
			fmt.Printf("planned changes present: %d\nplanned but wrong: %d\nunplanned differences: %d\nnewly listed without a record: %d\n", d.Planned, d.Wrong, d.Unplanned, d.Dangling)
			for i, n := range notes {
				if i == 20 {
					break
				}
				fmt.Println(" ", n)
			}
			if d.Wrong+d.Unplanned+d.Dangling > 0 {
				return errors.New("verification failed")
			}
		}
	case "compare":
		n, err := compare(*src, *dst, list)
		if err != nil {
			return err
		}
		fmt.Printf("listed chunks: identical %d, only actors differ %d, same blocks but other records differ %d, different blocks %d, absent %d\n",
			n.Identical, n.ActorsOnly, n.SameBlocks, n.Differ, n.Absent)
	default:
		return errors.New(usage)
	}
	return nil
}
