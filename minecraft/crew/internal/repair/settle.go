package repair

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// DefaultSettle is how long the arena must have been idle before a copy of the
// world is trusted. A copy can lag the running server even after `save hold`
// and `save query`: on the lab, copies started 1 s and 32 s after an arena run
// lacked 234 gate blocks the server had, and copies from 61 s on were right.
// This is a margin over that, not a proven limit.
const DefaultSettle = 90 * time.Second

// settleRecheck is the least time between log reads, so that a clock running
// ahead of the server's does not turn the wait into a busy loop.
const settleRecheck = 5 * time.Second

// Settler holds back a copy of the world while recent block changes may be
// missing from it. Comparing copies cannot stand in for waiting: two quick ones
// have agreed and both been wrong.
//
// The arena's last use is read from the server log as ticking areas added or
// removed, which director runs, repairs and rebuilds all do. A run longer than
// the window leaves nothing recent there, which is what Check is for. Both miss
// blocks changed without a ticking area. Fill replies are no use: the lab's
// unit kit fills its work yards every minute, so they never stop.
type Settler struct {
	Window time.Duration // zero or less turns the wait off
	// Log returns what the server logged in the last since, by the server's
	// clock, each line led by the RFC3339 time the container runtime gave it.
	Log   func(ctx context.Context, since time.Duration) (string, error)
	Now   func() time.Time
	Sleep func(context.Context, time.Duration)
	Say   func(string)
	// Check, when set, can refuse the copy outright. It runs before any wait
	// and again before Wait returns, since a run can start during one.
	Check func() error
}

// Wait returns once a copy may be taken. changed is when this process last
// changed a block, zero if it has not. A log that cannot be read is waited out
// in full, since it cannot rule out a run that just ended.
func (s Settler) Wait(ctx context.Context, changed time.Time) error {
	if s.Window <= 0 {
		return nil
	}
	var newest time.Time // latest use the log has shown
	for said, waitedOut := false, false; ; {
		if s.Check != nil {
			if err := s.Check(); err != nil {
				return err
			}
		}
		if waitedOut {
			return nil
		}
		used, err := s.lastUse(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.Say(fmt.Sprintf("waiting %s before copying the world, in case the arena was just used: cannot read the server log (%s)",
				s.Window, strings.ReplaceAll(err.Error(), "\n", "; ")))
			s.Sleep(ctx, s.Window)
			if err := ctx.Err(); err != nil {
				return err
			}
			waitedOut = true
			continue
		}
		now := s.Now()
		var left time.Duration
		var why string
		if !changed.IsZero() {
			left = changed.Add(s.Window).Sub(now)
			why = "this run changed blocks"
		}
		if !used.IsZero() {
			// The server still has the line inside the window, so there is
			// time to wait whatever this machine's clock makes of its age.
			if d := min(max(s.Window-now.Sub(used), settleRecheck), s.Window); d > left {
				left = d
				why = fmt.Sprintf("the server log shows the arena in use %s ago", max(now.Sub(used), 0).Round(time.Second))
			}
		}
		if left <= 0 {
			return nil
		}
		if !said || used.After(newest) {
			s.Say(fmt.Sprintf("waiting %s before copying the world: %s, and a copy taken sooner can miss blocks",
				(left + time.Second - 1).Truncate(time.Second), why))
			said = true
		}
		if used.After(newest) {
			newest = used
		}
		s.Sleep(ctx, left)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// lastUse is the time of the latest ticking area change the log still holds, or
// zero. A line without a time means this is not the server's log as asked for,
// such as the runtime's own complaint printed in its place.
func (s Settler) lastUse(ctx context.Context) (time.Time, error) {
	out, err := s.Log(ctx, s.Window)
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		stamp, message, _ := strings.Cut(line, " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return time.Time{}, fmt.Errorf("repair: log line without a time: %.120q", line)
		}
		used := strings.Contains(message, "Added ticking area") || strings.Contains(message, "Removed ticking area")
		if used && at.After(last) {
			last = at
		}
	}
	return last, nil
}
