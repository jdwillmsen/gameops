package main

// The conformance run has a creative builder stamp the quirks set with the
// same skill a task runs, then asks the server about every cell. A cell may be
// wrong only if the build said it left it out.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/quirks"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const (
	// pageLimit bounds one page's build.
	pageLimit = 6 * time.Minute
	// pageSpacing keeps one page's platform clear of the next.
	pageSpacing = 48
	// settleWait lets a falling block land before the cells are read.
	settleWait = 2 * time.Second
)

const (
	verdictExact    = "exact"
	verdictReported = "reported"
	verdictWrong    = "WRONG"
)

type finding struct {
	cell    quirks.Cell
	at      protocol.BlockPos
	right   bool
	got     string
	verdict string
}

// judge marks each wrong cell as reported when the build named its position as
// left out, and as wrong otherwise. A door's upper half is made by the same
// placement as its lower one, so it goes with it. It returns how many cells the
// build said it left out and yet stand right.
func judge(found []finding, leftOut map[protocol.BlockPos]bool) (stands int) {
	for i := range found {
		f := &found[i]
		below := protocol.BlockPos{f.at.X(), f.at.Y() - 1, f.at.Z()}
		switch {
		case f.right:
			f.verdict = verdictExact
			if leftOut[f.at] {
				stands++
			}
		case leftOut[f.at] || f.cell.States["upper_block_bit"] == true && leftOut[below]:
			f.verdict = verdictReported
		default:
			f.verdict = verdictWrong
		}
	}
	return stands
}

// summary is the table of results by kind of quirk, and then each cell that
// was not exact.
func resultTable(found []finding) string {
	var kinds []string
	count := map[string]map[string]int{}
	for _, f := range found {
		if count[f.cell.Kind] == nil {
			count[f.cell.Kind] = map[string]int{}
			kinds = append(kinds, f.cell.Kind)
		}
		count[f.cell.Kind][f.verdict]++
	}
	var sb strings.Builder
	sb.WriteString("| kind | cells | exact | reported | wrong |\n|---|---|---|---|---|\n")
	total := map[string]int{}
	for _, k := range kinds {
		c := count[k]
		fmt.Fprintf(&sb, "| %s | %d | %d | %d | %d |\n", k, c[verdictExact]+c[verdictReported]+c[verdictWrong], c[verdictExact], c[verdictReported], c[verdictWrong])
		for v, n := range c {
			total[v] += n
		}
	}
	fmt.Fprintf(&sb, "| all | %d | %d | %d | %d |\n\n", len(found), total[verdictExact], total[verdictReported], total[verdictWrong])
	for _, f := range found {
		if f.verdict != verdictExact {
			fmt.Fprintf(&sb, "- %s, %s: want `%s`, holds `%s`\n", f.verdict, f.cell.Kind, quirks.Spell(f.cell.Block, f.cell.States), f.got)
		}
	}
	return sb.String()
}

// executeConform returns how many cells are wrong without the build saying so.
func executeConform(ctx context.Context, c config, name string, con *safeConsole, out io.Writer) (int, error) {
	say := func(f string, a ...any) { fmt.Fprintf(out, "placecal: "+f+"\n", a...) }
	pages, err := quirks.Pages()
	if err != nil {
		return 0, err
	}
	if err := checkPages(c, pages); err != nil {
		return 0, err
	}
	runCtx, cancel := context.WithTimeout(ctx, c.maxDuration)
	defer cancel()
	var u *unit
	for try := 0; try < 4; try++ {
		if u, err = join(runCtx, c.addr, name, out); err == nil {
			if u.ready(runCtx, 20*time.Second) {
				break
			}
			u.close()
			err = fmt.Errorf("no position from the server")
		}
		say("join %s: %v; retrying", name, err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return 0, err
	}
	defer u.close()

	saved, err := readGamerules(con)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err := restoreGamerules(con, saved); err != nil {
			say("cleanup: gamerules: %v", err)
		}
	}()
	if err := freezeGamerules(con); err != nil {
		return 0, err
	}

	var all []finding
	var failed error
	var notes strings.Builder
	for i, page := range pages {
		origin, x0, x1, z0, z1 := pageBounds(c, i, page)
		f := origin.Y()
		area := areaName(i)
		_, _ = con.Exec("tickingarea remove " + area)
		defer func() { _, _ = con.Exec("tickingarea remove " + area) }()
		if _, err := con.Exec(fmt.Sprintf("tickingarea add %d %d %d %d %d %d %s", x0, f, z0, x1, f, z1, area)); err != nil {
			return 0, err
		}
		defer func() {
			_, _ = con.Exec(fmt.Sprintf("fill %d %d %d %d %d %d air", x0, f-1, z0, x1, f+6, z1))
		}()
		// Two layers of floor, so that water poured into it stays.
		if err := con.retry(runCtx, fmt.Sprintf("fill %d %d %d %d %d %d stone", x0, f-1, z0, x1, f, z1), "blocks filled"); err != nil {
			return 0, err
		}
		if _, err := con.Exec(fmt.Sprintf("fill %d %d %d %d %d %d air", x0, f+1, z0, x1, f+6, z1)); err != nil {
			return 0, err
		}
		if _, err := con.Exec(fmt.Sprintf("gamemode creative %q", u.name)); err != nil {
			return 0, err
		}
		if _, err := con.Exec(fmt.Sprintf("tp %q %d.5 %d %d.5", u.name, origin.X(), f+1, origin.Z()-2)); err != nil {
			return 0, err
		}
		if !u.waitFor(runCtx, 40*time.Second, func() bool {
			n, ok := u.store.Block(origin)
			feet := u.actuator().Pose().Feet
			return ok && n == "stone" && u.tracker.Creative() && feet.Y() > float32(f) && feet.X() > float32(x0) && feet.X() < float32(x1)
		}) {
			return 0, fmt.Errorf("%s never arrived on the platform, or is not creative", u.name)
		}
		time.Sleep(time.Second)

		rep, skipped, err := stamp(runCtx, u, skill.BuildSpec{Cells: skill.BlueprintCells(page.Blueprint, origin, 0)})
		say("page %d: %+v", i+1, rep)
		fmt.Fprintf(&notes, "- page %d: placed %d of %d, left out for state %v, for item %v, uncontained %d", i+1, rep.Placed, rep.Total, rep.SkippedState, rep.SkippedItem, rep.Uncontained)
		if err != nil {
			fmt.Fprintf(&notes, ", failed: %v", err)
			failed = errors.Join(failed, fmt.Errorf("page %d: %w", i+1, err))
		}
		notes.WriteString("\n")
		time.Sleep(settleWait)

		if i == 0 {
			if err := control(con, origin, page); err != nil {
				return 0, err
			}
		}
		var cells []finding
		for _, cell := range page.Cells {
			p := protocol.BlockPos{origin.X() + int32(cell.Pos.X), f + int32(cell.Pos.Y), origin.Z() + int32(cell.Pos.Z)}
			want := cell.States
			if cell.Block == "water" {
				want = map[string]any{"liquid_depth": 0}
			}
			reply, err := con.Exec(fmt.Sprintf("testforblock %d %d %d %s", p.X(), p.Y(), p.Z(), quirks.Spell(cell.Block, want)))
			if err != nil {
				return 0, err
			}
			if strings.Contains(reply, "Syntax error") {
				return 0, fmt.Errorf("testforblock %s: %s", quirks.Spell(cell.Block, want), strings.TrimSpace(reply))
			}
			got := "unknown"
			if n, props, known := u.store.State(p); known {
				got = quirks.Spell(n, props)
			}
			cells = append(cells, finding{cell: cell, at: p, right: strings.Contains(reply, found), got: got})
		}
		leftOut := map[protocol.BlockPos]bool{}
		for _, p := range skipped {
			leftOut[p] = true
		}
		if stands := judge(cells, leftOut); stands > 0 {
			fmt.Fprintf(&notes, "- page %d: %d cell(s) reported as left out, yet standing right\n", i+1, stands)
		}
		all = append(all, cells...)
	}
	text := notes.String() + "\n" + resultTable(all)
	say("results\n%s", text)
	if err := os.WriteFile(c.conform, []byte(text), 0o644); err != nil {
		return 0, err
	}
	return len(slices.DeleteFunc(all, func(f finding) bool { return f.verdict != verdictWrong })), failed
}

const found = "Successfully found the block"

// control checks that the server holds testforblock to the states it is given:
// a log that stands on one axis must not be found on another. Without that the
// read-back would pass any state.
func control(con *safeConsole, origin protocol.BlockPos, page quirks.Page) error {
	for _, cell := range page.Cells {
		axis, ok := cell.States["pillar_axis"]
		if !ok {
			continue
		}
		other := "x"
		if axis == "x" {
			other = "z"
		}
		reply, err := con.Exec(fmt.Sprintf("testforblock %d %d %d %s", origin.X()+int32(cell.Pos.X), origin.Y()+int32(cell.Pos.Y), origin.Z()+int32(cell.Pos.Z),
			quirks.Spell(cell.Block, map[string]any{"pillar_axis": other})))
		if err != nil {
			return err
		}
		if strings.Contains(reply, found) {
			return fmt.Errorf("control failed: the server found a log on an axis it does not have")
		}
		return nil
	}
	return fmt.Errorf("control failed: the first page has no log")
}

// stamp runs the builder skill on the unit until it ends.
func stamp(ctx context.Context, u *unit, spec skill.BuildSpec) (rep skill.BuildReport, leftOut []protocol.BlockPos, err error) {
	ctx, cancel := context.WithTimeout(ctx, pageLimit)
	defer cancel()
	u.driven.Store(true)
	defer u.driven.Store(false)
	b := skill.NewBuild(u.store, func() belief.Snapshot { return u.tracker.Snapshot() }, spec)
	if err := b.Ready(u.tracker.Snapshot()); err != nil {
		return b.Report(), nil, err
	}
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			b.Stop(u.actuator())
			return b.Report(), b.LeftOut(), ctx.Err()
		case <-u.ended:
			return b.Report(), b.LeftOut(), u.failure()
		case <-ticker.C:
		}
		if st, err := b.Step(ctx, u.actuator()); st != skill.Running {
			return b.Report(), b.LeftOut(), err
		}
	}
}

// pageBounds is where a page is stamped and the ground it writes around it.
func pageBounds(c config, i int, page quirks.Page) (origin protocol.BlockPos, x0, x1, z0, z1 int32) {
	origin = protocol.BlockPos{int32(c.originX + pageSpacing*i), int32(c.floorY), int32(c.originZ)}
	size := page.Blueprint.Size
	return origin, origin.X() - 4, origin.X() + int32(size.X) + 4, origin.Z() - 4, origin.Z() + int32(size.Z) + 4
}

// checkPages refuses, before anything is written, an origin from which a page
// would reach the Colosseum.
func checkPages(c config, pages []quirks.Page) error {
	for i, page := range pages {
		_, x0, x1, z0, z1 := pageBounds(c, i, page)
		if x1 >= colosseumX1 && x0 <= colosseumX2 && z1 >= colosseumZ1 && z0 <= colosseumZ2 {
			return fmt.Errorf("page %d (x %d..%d, z %d..%d) intersects the Colosseum; pick another origin", i+1, x0, x1, z0, z1)
		}
	}
	return nil
}
