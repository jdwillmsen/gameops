package insight

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

const (
	// Tick is how often the rules run. Twenty series are cheap; ten seconds
	// keeps a stalled unit visible within one poll of the console.
	Tick = 10 * time.Second

	// lookback must cover the baseline and recent windows plus the history R3
	// needs for its per-template durations, and R6's window with a margin so
	// a unit's connection state at the window's start is visible.
	lookback = 75 * time.Minute

	pageSize = 200
	maxPages = 50
)

// Runner evaluates the rules on a tick against the event store.
type Runner struct {
	Store   events.Store
	Cfg     Config
	Tracker *Tracker
	Now     func() time.Time
	// Worlds, when set, maps each rostered unit to its world. A unit it leaves
	// out is no longer declared.
	Worlds func() map[string]string
	// Online, when set, says which units are connected now.
	Online func() map[string]bool
	// Activity, when set, says what each unit is doing now. R7 is off without
	// it.
	Activity func(context.Context) map[string]UnitNow
	// open is the last tick's running tasks, kept because a task can outlast
	// the lookback and R3 must not lose it when it is most overdue.
	open   []OpenTask
	stalls Stalls
	idle   map[string]idling
	// watching is when the first tick ran.
	watching time.Time
	// Stopped, when set, says which units are declared as not running.
	Stopped func() map[string]bool
	// InWorld, when set, maps each unit that is in the world to the name of
	// its connection. Without it every online unit counts as being there. A
	// unit can be online and not in it: a server restart leaves it running
	// and polled while it reconnects.
	InWorld func() map[string]string
	// gone is, per unit, the minutes that are no sample of its work; wasGone
	// whether it was offline or stopped at the last tick, and out whether it
	// was not in the world, for that or any reason. joining is since when it
	// has been online and not in the world, connection the one it was last in
	// on, lastBack when it last came back, and warming since when it has been
	// back and not yet up to speed.
	gone       map[string]map[int64]bool
	wasGone    map[string]bool
	out        map[string]bool
	joining    map[string]time.Time
	connection map[string]string
	lastBack   map[string]time.Time
	warming    map[string]time.Time
	// lastStop is when each unit was last seen declared stopped, for R8.
	lastStop map[string]time.Time
}

func NewRunner(s events.Store, t *Tracker) *Runner {
	return &Runner{Store: s, Cfg: DefaultConfig(), Tracker: t, Now: time.Now}
}

// Run blocks until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	tk := time.NewTicker(Tick)
	defer tk.Stop()
	for {
		r.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// Once runs one evaluation. A store that cannot be read leaves the insights
// as they were: not knowing is not the same as everything being fine.
func (r *Runner) Once(ctx context.Context) {
	now := r.Now()
	if r.watching.IsZero() {
		r.watching = now
	}
	evs, err := r.load(ctx, now)
	if err != nil {
		return
	}
	open, history := Derive(evs)
	open = append(carried(r.open, evs, now.Add(-lookback)), open...)
	var worlds map[string]string
	if r.Worlds != nil {
		worlds = r.Worlds()
	}
	open = declared(open, worlds)
	r.open = open
	var activity map[string]UnitNow
	if r.Activity != nil {
		activity = r.Activity(ctx)
	}
	// The report narrows only what is judged now. It is just the latest poll,
	// and a task past the lookback cannot be derived again once dropped from
	// r.open.
	in := Input{Now: now, Watching: r.watching, Events: evs, Open: reported(open, activity), Worlds: worlds}
	if r.Online != nil {
		in.Online = r.Online()
		in.Away = r.away(now, in.Online, evs)
		in.Stopped = r.lastStop
	}
	fs := Evaluate(r.Cfg, in, history)
	if r.Activity != nil {
		settle(activity, evs)
		var stalled []Finding
		r.stalls, stalled = NoProgress(r.Cfg, now, r.stalls, activity)
		for _, f := range uncovered(stalled, fs) {
			f.Evidence = stallEvidence(evs, f.Unit, activity[f.Unit].Task)
			fs = append(fs, f)
		}
		var idle []Finding
		r.idle, idle = IdleUnits(r.Cfg, now, r.idle, activity)
		fs = append(fs, uncovered(idle, fs)...)
	}
	r.Tracker.Apply(now, fs)
}

func (r *Runner) load(ctx context.Context, now time.Time) ([]unitlog.Event, error) {
	// Newest first: when the page cap bites it is the oldest history that is
	// left out, never the present the rules are judging.
	evs, _, err := events.Scan(ctx, r.Store, events.Query{Since: now.Add(-lookback), Until: now, Limit: pageSize}, maxPages)
	if err != nil {
		return nil, err
	}
	out := unitlog.FromAll(evs)
	slices.Reverse(out)
	return out, nil
}

// away notes who is not there to work now, and returns each unit's minutes
// that R2 is not to sample and can still look at. A unit that comes back to
// the world, from being offline or from a connection lost under it, is given
// until it is up to speed, since joining and taking up work take a while and
// are no drop. One that was already being warned about, or that came back
// a short while ago, is given none: a slow unit must not hide in its blips.
func (r *Runner) away(now time.Time, online map[string]bool, evs []unitlog.Event) map[string]map[int64]bool {
	if r.gone == nil {
		r.gone, r.wasGone = map[string]map[int64]bool{}, map[string]bool{}
		r.out, r.joining, r.connection = map[string]bool{}, map[string]time.Time{}, map[string]string{}
		r.lastBack, r.warming, r.lastStop = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
	}
	var stopped map[string]bool
	if r.Stopped != nil {
		stopped = r.Stopped()
	}
	var inWorld map[string]string
	if r.InWorld != nil {
		inWorld = r.InWorld()
	}
	minute := now.Unix() / 60
	oldest := minute - int64(r.Cfg.BaselineMinutes+r.Cfg.RecentMinutes+1)
	for u, up := range online {
		if stopped[u] {
			r.lastStop[u] = now
			delete(r.lastBack, u)
		}
		gone := !up || stopped[u]
		connection, in := inWorld[u]
		in = in || r.InWorld == nil
		eligible := now.Sub(r.lastBack[u]) >= r.Cfg.RejoinEvery && !r.Tracker.firing(RuleThroughput, u)
		excused, back := false, false
		switch {
		case gone:
			delete(r.warming, u)
			delete(r.joining, u)
			excused = true
		case !in:
			delete(r.warming, u)
			from, ok := r.joining[u]
			if !ok {
				from, r.joining[u] = now, now
			}
			excused = eligible && now.Sub(from) < r.Cfg.JoinLimit
		default:
			delete(r.joining, u)
			// A connection replaced between two ticks is a return too.
			last, seen := r.connection[u]
			if r.out[u] || (seen && connection != last) {
				back = true
				if eligible {
					r.warming[u] = now
				}
				// A unit never yet seen in the world, as before the first poll,
				// was not away: it must not use up the next return's grace.
				if seen {
					r.lastBack[u] = now
				}
			}
			r.connection[u] = connection
		}
		since, warming := r.warming[u]
		// The minute it is first back in, or up to speed in, is only part of
		// one.
		if excused || back || r.wasGone[u] || warming {
			if r.gone[u] == nil {
				r.gone[u] = map[int64]bool{}
			}
			r.gone[u][minute] = true
		}
		if warming && !now.Before(upToSpeed(r.Cfg, u, since, evs)) {
			delete(r.warming, u)
		}
		r.wasGone[u], r.out[u] = gone, gone || !in
	}
	for u, ms := range r.gone {
		maps.DeleteFunc(ms, func(m int64, _ bool) bool { return m < oldest })
		if len(ms) == 0 {
			delete(r.gone, u)
		}
	}
	return r.gone
}

// upToSpeed is when a unit back since since counts again: cfg.RejoinSettle
// after its first completion, and after cfg.RejoinLimit whatever it has done,
// so that one that never works is still warned about. es must be oldest first.
func upToSpeed(cfg Config, unit string, since time.Time, es []unitlog.Event) time.Time {
	limit := since.Add(cfg.RejoinLimit)
	for _, e := range es {
		if e.Unit == unit && e.Useful() && e.At.After(since) {
			if at := e.At.Add(cfg.RejoinSettle); at.Before(limit) {
				return at
			}
			break
		}
	}
	return limit
}

// carried returns the tasks of prev whose start has left the window and which
// nothing since has ended. A later start or a disconnect on the same unit ends
// one too, so a lost end event cannot keep it open for good.
func carried(prev []OpenTask, evs []unitlog.Event, windowStart time.Time) []OpenTask {
	var out []OpenTask
next:
	for _, t := range prev {
		if !t.Since.Before(windowStart) {
			continue
		}
		for _, e := range evs {
			if e.Task == t.Task {
				switch e.Kind {
				case unitlog.KindTaskDone, unitlog.KindTaskFailed, "task_cancelled", "task_ended":
					continue next
				}
			}
			if e.Unit == t.Unit && (e.Kind == unitlog.KindOffline || e.Kind == unitlog.KindTaskStarted) {
				continue next
			}
		}
		out = append(out, t)
	}
	return out
}

// declared drops the tasks of units taken out of the declaration, which nothing
// else would end. An empty list is one that was not read, not one that removed
// every unit.
func declared(open []OpenTask, units map[string]string) []OpenTask {
	if len(units) == 0 {
		return open
	}
	return slices.DeleteFunc(open, func(t OpenTask) bool {
		_, ok := units[t.Unit]
		return !ok
	})
}

// reported keeps the open tasks that their units do not deny running: a task
// that ended while nothing was recording leaves no end event, and a unit that
// then rests starts nothing to show it. A unit with no report keeps its tasks,
// as does one that has never answered until it is known to be gone: stopping a
// unit records nothing that would end its task.
func reported(open []OpenTask, units map[string]UnitNow) []OpenTask {
	var out []OpenTask
	for _, t := range open {
		if u, ok := units[t.Unit]; !ok || u.Task == t.Task || (u.Seen.IsZero() && !u.Gone) {
			out = append(out, t)
		}
	}
	return out
}

// Derive finds the tasks still running and the finished durations per
// template. A unit runs one task at a time, so its next start or its going
// offline closes a task whose end was never recorded. A roll-up has no single
// run time, so it adds none.
func Derive(evs []unitlog.Event) ([]OpenTask, map[string][]time.Duration) {
	started := map[string]unitlog.Event{}
	order := []string{}
	history := map[string][]time.Duration{}
	endUnit := func(unit string) {
		maps.DeleteFunc(started, func(_ string, st unitlog.Event) bool { return st.Unit == unit })
	}
	for _, e := range evs {
		switch e.Kind {
		case unitlog.KindOffline:
			endUnit(e.Unit)
		case unitlog.KindTaskStarted:
			endUnit(e.Unit)
			if e.Task != "" {
				if _, ok := started[e.Task]; !ok {
					order = append(order, e.Task)
				}
				started[e.Task] = e
			}
		case unitlog.KindTaskDone, unitlog.KindTaskFailed, "task_cancelled", "task_ended":
			delete(started, e.Task)
			if e.Kind == unitlog.KindTaskDone && e.Template != "" && e.Duration > 0 {
				history[e.Template] = append(history[e.Template], e.Duration)
			}
		}
	}
	var open []OpenTask
	for _, id := range order {
		if st, ok := started[id]; ok {
			open = append(open, OpenTask{Task: id, StartID: st.ID, Unit: st.Unit, Template: st.Template, Since: st.At})
			// A task started again is in order twice.
			delete(started, id)
		}
	}
	return open, history
}

// settle tells each unit's activity what the events say has ended for it.
func settle(activity map[string]UnitNow, evs []unitlog.Event) {
	for _, e := range evs {
		u, ok := activity[e.Unit]
		if !ok {
			continue
		}
		// A roll-up is dated by its first finish.
		done := e.At
		if e.Last.After(done) {
			done = e.Last
		}
		switch {
		case e.Useful() && done.After(u.DoneAt):
			u.DoneAt = done
		case e.Kind == "task_cancelled":
			u.Cancelled = append(u.Cancelled, e.Task)
		default:
			continue
		}
		activity[e.Unit] = u
	}
}
