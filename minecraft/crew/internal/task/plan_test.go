package task

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const planJSON = `[{"template":"gather_and_deposit","item":"cobblestone","qty":4,"chest":{"x":1,"y":64,"z":2}},
{"template":"haul","items":{"cobblestone":4},"from":[{"x":1,"y":64,"z":2}],"to":{"x":3,"y":64,"z":2}}]`

func TestParsePlan(t *testing.T) {
	if p, err := ParsePlan(""); p != nil || err != nil {
		t.Errorf("empty = %v, %v; want no plan", p, err)
	}
	p, err := ParsePlan(planJSON)
	if err != nil || len(p) != 2 || p[1].Task.Template != "haul" || p[1].Hold != nil {
		t.Fatalf("plan = %+v, err %v", p, err)
	}
	step := `{"template":"goto","to":{"x":0,"y":0,"z":0}}`
	tooMany := "[" + strings.Repeat(step+",", MaxPlanSteps) + step + "]"
	for _, bad := range []string{`{}`, `[]`, `[{"template":"dig"}]`, `[1]`, `[{"template":"goto","to":{"x":9999,"y":0,"z":0}}]`, tooMany} {
		if _, err := ParsePlan(bad); err == nil {
			t.Errorf("ParsePlan(%.40s) accepted", bad)
		}
	}
}

func TestPlannerRotatesAndYieldsToOtherWork(t *testing.T) {
	h := newHarness(t, time.Minute, 0)
	plan, err := ParsePlan(planJSON)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	p.now = func() time.Time { return h.clock }

	p.Step()
	tasks := h.r.List()
	if len(tasks) != 1 || tasks[0].Template != "gather_and_deposit" {
		t.Fatalf("after first step: %+v", tasks)
	}
	p.Step()
	if len(h.r.List()) != 1 {
		t.Fatal("submitted again while busy")
	}
	h.tick(10)
	if got := stateOf(t, h.r, tasks[0].ID); got.State != Done {
		t.Fatalf("first = %+v", got)
	}
	p.Step()
	if l := h.r.List(); len(l) != 2 || l[1].Template != "haul" {
		t.Fatalf("second step: %+v", l)
	}

	// A foreign task queued behind the plan's running one cancels the plan's.
	h.tick(1)
	other, _ := h.r.Submit(tpl())
	preempted := p.ours
	p.Step()
	if got := stateOf(t, h.r, preempted); got.State != Cancelled {
		t.Errorf("plan task = %+v, want cancelled for the waiting task", got)
	}
	if got := stateOf(t, h.r, other.ID); got.State != Queued {
		t.Errorf("other = %+v", got)
	}

	// Its own preemption does not pause the plan: once the other work is
	// done, the rotation picks up at the next poll.
	h.tick(10)
	if got := stateOf(t, h.r, other.ID); got.State != Done {
		t.Fatalf("other = %+v", got)
	}
	n := len(h.r.List())
	p.Step()
	if l := h.r.List(); len(l) != n+1 || l[n].Template != "gather_and_deposit" {
		t.Fatalf("after other work: %+v", l)
	}
}

func TestPlannerPausesWhenItsTaskIsStopped(t *testing.T) {
	h := newHarness(t, time.Minute, 0)
	plan, err := ParsePlan(planJSON)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	p.now = func() time.Time { return h.clock }

	p.Step()
	h.tick(1)
	stopped := h.r.List()[0].ID
	if _, err := h.r.Cancel(stopped); err != nil {
		t.Fatal(err)
	}
	for _, wait := range []time.Duration{0, planPoll, 9 * time.Minute} {
		h.clock = h.clock.Add(wait)
		p.Step()
		if l := h.r.List(); len(l) != 1 {
			t.Fatalf("resubmitted %v after a stop: %+v", wait, l)
		}
	}
	h.clock = h.clock.Add(time.Minute)
	p.Step()
	if l := h.r.List(); len(l) != 2 || l[1].Template != "haul" {
		t.Fatalf("after the pause: %+v", l)
	}
}

func TestPlannerWaitsForItsGate(t *testing.T) {
	h := newHarness(t, time.Minute, 0)
	plan, err := ParsePlan(planJSON)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	open := false
	p.Gate = func() bool { return open }
	p.Step()
	if l := h.r.List(); len(l) != 0 {
		t.Fatalf("submitted while shut: %+v", l)
	}
	open = true
	p.Step()
	if l := h.r.List(); len(l) != 1 {
		t.Fatalf("after opening: %+v", l)
	}
}

const goalJSON = `[{"template":"withdraw","items":{"bread":8},"chest":{"x":1,"y":64,"z":2},"hold":{"item":"bread","count":4}},
{"template":"craft","item":"torch","count":16,"hold":{"item":"torch","count":8}},
{"template":"goto","to":{"x":0,"y":64,"z":0}}]`

func TestParsePlanReadsHold(t *testing.T) {
	p, err := ParsePlan(goalJSON)
	if err != nil || len(p) != 3 {
		t.Fatalf("plan = %+v, err %v", p, err)
	}
	if h := p[0].Hold; h == nil || h.Item != "bread" || h.Count != 4 || p[0].Task.Template != "withdraw" {
		t.Errorf("step 1 = %+v", p[0])
	}
	if p[2].Hold != nil {
		t.Errorf("step 3 has a hold: %+v", p[2].Hold)
	}
	step := func(hold string) string {
		return `[{"template":"goto","to":{"x":0,"y":0,"z":0},"hold":` + hold + `}]`
	}
	for _, bad := range []string{`null`, `4`, `{}`, `{"item":"bread"}`, `{"count":4}`, `{"item":"Bread","count":4}`,
		`{"item":"bread","count":0}`, `{"item":"bread","count":257}`, `{"item":"bread","count":4,"max":8}`} {
		if _, err := ParsePlan(step(bad)); err == nil {
			t.Errorf("hold %s accepted", bad)
		}
	}
}

type goalRig struct {
	*harness
	p *Planner
}

func newGoalRig(t *testing.T, raw string) *goalRig {
	t.Helper()
	h := newHarness(t, time.Minute, 0)
	plan, err := ParsePlan(raw)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	p.now = func() time.Time { return h.clock }
	return &goalRig{harness: h, p: p}
}

func (g *goalRig) carry(items map[string]int) {
	g.snap.Inventory = nil
	for name, n := range items {
		g.snap.Inventory = append(g.snap.Inventory, belief.Item{Name: name, Count: n})
	}
}

// submits steps the planner once and names the template it submitted, or "".
func (g *goalRig) submits() string {
	n := len(g.r.List())
	g.p.Step()
	l := g.r.List()
	if len(l) == n {
		return ""
	}
	return l[len(l)-1].Template
}

// finishes runs the submitted task to its end, the unit gaining these items.
func (g *goalRig) finishes(items map[string]int) {
	g.tick(10)
	g.carry(items)
}

func TestPlannerRunsTheFirstUnmetGoal(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	if got := g.submits(); got != "withdraw" {
		t.Fatalf("with nothing carried: %q", got)
	}
	g.finishes(map[string]int{"bread": 8})
	if got := g.submits(); got != "craft" {
		t.Fatalf("with bread held: %q", got)
	}
	g.finishes(map[string]int{"bread": 8, "torch": 16})
	for i := range 2 {
		if got := g.submits(); got != "goto" {
			t.Fatalf("all goals met, round %d: %q", i, got)
		}
		g.finishes(map[string]int{"bread": 8, "torch": 16})
	}
	g.carry(map[string]int{"bread": 3, "torch": 16})
	if got := g.submits(); got != "withdraw" {
		t.Fatalf("bread ran low: %q", got)
	}
}

func TestPlannerRepeatsAGoalThatIsGettingCloser(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	for _, have := range []int{1, 2, 3} {
		if got := g.submits(); got != "withdraw" {
			t.Fatalf("at %d bread: %q", have-1, got)
		}
		g.finishes(map[string]int{"bread": have})
	}
}

func TestPlannerBacksOffAGoalThatGetsNowhere(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	g.submits()
	g.finishes(nil)
	if got := g.submits(); got != "craft" {
		t.Fatalf("after a run that brought no bread: %q", got)
	}
	g.finishes(nil)
	if got := g.submits(); got != "goto" {
		t.Fatalf("both goals stuck: %q", got)
	}
	g.finishes(nil)
	g.clock = g.clock.Add(goalBackoff)
	if got := g.submits(); got != "withdraw" {
		t.Fatalf("after the back-off: %q", got)
	}
}

func TestPlannerBacksOffAFailedGoal(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	ok := g.r.newSkills
	g.r.newSkills = func(Template) ([]skill.Skill, error) {
		return []skill.Skill{&fakeSkill{name: "withdraw", failWith: errors.New("chest is empty")}}, nil
	}
	g.submits()
	g.r.newSkills = ok
	g.tick(2)
	if got := stateOf(t, g.r, g.p.ours); got.State != Failed {
		t.Fatalf("task = %+v", got)
	}
	g.p.Step()
	g.clock = g.clock.Add(planRetry)
	if got := g.submits(); got != "craft" {
		t.Fatalf("after the failed withdraw: %q", got)
	}
}

func TestPlannerWithOnlyMetGoalsIsIdle(t *testing.T) {
	g := newGoalRig(t, `[{"template":"craft","item":"torch","count":16,"hold":{"item":"torch","count":8}}]`)
	g.carry(map[string]int{"torch": 8})
	if got := g.submits(); got != "" {
		t.Fatalf("submitted %q with the goal met", got)
	}
}

func TestPlannerWaitsForTheInventory(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	g.snap.InventoryPending = true
	if got := g.submits(); got != "" {
		t.Fatalf("judged an unknown inventory: %q", got)
	}
	g.snap.InventoryPending = false
	if got := g.submits(); got != "withdraw" {
		t.Fatalf("once known: %q", got)
	}
}

// Out of the world the unit's inventory is empty and not marked as pending.
func TestPlannerJudgesNoGoalBeforeTheUnitHasJoined(t *testing.T) {
	g := newGoalRig(t, goalJSON)
	g.snap = belief.Snapshot{}
	if got := g.submits(); got != "" {
		t.Fatalf("submitted %q before the first spawn", got)
	}
	g.snap = belief.Snapshot{Spawned: true}
	g.carry(map[string]int{"bread": 4, "torch": 8})
	if got := g.submits(); got != "goto" {
		t.Fatalf("once joined with both goals met: %q", got)
	}
}

func TestPlannerJudgesNoGoalBetweenSessions(t *testing.T) {
	g := newGoalRig(t, `[{"template":"craft","item":"torch","count":16,"hold":{"item":"torch","count":8}}]`)
	g.carry(map[string]int{"torch": 8})
	if got := g.submits(); got != "" {
		t.Fatalf("submitted %q with the goal met", got)
	}
	g.snap = belief.Snapshot{}
	if got := g.submits(); got != "" {
		t.Fatalf("submitted %q while disconnected", got)
	}
	g.snap = belief.Snapshot{Spawned: true, InventoryPending: true}
	if got := g.submits(); got != "" {
		t.Fatalf("submitted %q before the inventory arrived", got)
	}
}

func TestPlannerSaysWhenItsWorkIsDue(t *testing.T) {
	h := newHarness(t, time.Minute, 0)
	plan, err := ParsePlan(planJSON)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	p.now = func() time.Time { return h.clock }
	open := false
	p.Gate = func() bool { return open }
	if p.Step(); p.Due() {
		t.Error("due while the gate is shut")
	}
	open = true
	if p.Step(); !p.Due() {
		t.Error("not due with a step to run")
	}
	h.tick(1)
	if _, err := h.r.Cancel(h.r.List()[0].ID); err != nil {
		t.Fatal(err)
	}
	if p.Step(); p.Due() {
		t.Error("due while stood down by a cancel")
	}
	h.clock = h.clock.Add(planPause)
	if p.Step(); !p.Due() {
		t.Error("not due once the pause is over")
	}
}

func TestPlannerWorkIsNotDueWithEveryGoalMet(t *testing.T) {
	g := newGoalRig(t, `[{"template":"craft","item":"torch","count":16,"hold":{"item":"torch","count":8}}]`)
	g.carry(map[string]int{"torch": 8})
	g.submits()
	if g.p.Due() {
		t.Error("due with the goal met")
	}
	g.carry(map[string]int{"torch": 0})
	g.p.backOff(0)
	g.submits()
	if !g.p.Due() {
		t.Error("an unmet goal that is backed off is still due")
	}
}

// An inventory not yet arrived judges no goal, whatever it seems to hold.
func TestPlannerWorkStaysDueUntilTheInventoryArrives(t *testing.T) {
	g := newGoalRig(t, `[{"template":"craft","item":"torch","count":16,"hold":{"item":"torch","count":8}}]`)
	g.carry(map[string]int{"torch": 8})
	g.snap.InventoryPending = true
	g.submits()
	if !g.p.Due() {
		t.Error("judged a goal met on an inventory still to come")
	}
}

// shaftLike reports what a mine_shaft does once it has nothing left to open.
type shaftLike struct {
	fakeSkill
	spent   *bool
	stalled bool
}

func (s *shaftLike) Spent() bool   { return s.spent != nil && *s.spent }
func (s *shaftLike) Stalled() bool { return s.stalled }

func TestPlannerRestsAStepThatFoundNothingToDo(t *testing.T) {
	h := newHarness(t, time.Minute, 0)
	spent := map[string]*bool{"gather_and_deposit": new(bool), "haul": new(bool)}
	h.r = NewRunner(func(tp Template) ([]skill.Skill, error) {
		return []skill.Skill{&shaftLike{fakeSkill: fakeSkill{name: tp.Template, order: &h.order}, spent: spent[tp.Template]}}, nil
	}, h.act, func() belief.Snapshot { return h.snap }, time.Minute, h.log)
	h.r.now = func() time.Time { return h.clock }
	plan, err := ParsePlan(planJSON)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(h.r, plan)
	p.now = func() time.Time { return h.clock }
	// run lets the plan submit once and finishes what it submitted.
	run := func() string {
		t.Helper()
		n := len(h.r.List())
		p.Step()
		l := h.r.List()
		if len(l) == n {
			return ""
		}
		h.tick(3)
		return l[len(l)-1].Template
	}
	expect := func(want string) {
		t.Helper()
		if got := run(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}

	*spent["gather_and_deposit"] = true
	expect("gather_and_deposit")
	expect("haul")
	expect("haul")
	*spent["haul"] = true
	expect("haul")
	expect("")
	if p.Due() {
		t.Error("work is still reported due with every step resting")
	}

	h.clock = h.clock.Add(spentRest)
	*spent["gather_and_deposit"], *spent["haul"] = false, false
	expect("gather_and_deposit")
	expect("haul")
	if !p.Due() {
		t.Error("no work reported due after the rest")
	}
}

// A step that got nothing done rests whether its task was done or failed, and
// only one with nothing left to do stops counting as work the unit ought to do.
func TestPlannerRestsAnIdleGoalStep(t *testing.T) {
	for name, tc := range map[string]struct {
		spent bool
		fails error
		rest  time.Duration
	}{
		"spent":             {spent: true, rest: spentRest},
		"spent short of it": {spent: true, fails: errors.New("short of the goal"), rest: spentRest},
		"stalled":           {rest: goalBackoff},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGoalRig(t, `[{"template":"gather_and_deposit","item":"cobblestone","qty":4,"chest":{"x":1,"y":64,"z":2},"hold":{"item":"cobblestone","count":4}}]`)
			g.r = NewRunner(func(Template) ([]skill.Skill, error) {
				return []skill.Skill{&shaftLike{fakeSkill: fakeSkill{name: "gather_and_deposit", failWith: tc.fails}, spent: &tc.spent, stalled: !tc.spent}}, nil
			}, g.act, func() belief.Snapshot { return g.snap }, time.Minute, g.log)
			g.r.now = func() time.Time { return g.clock }
			g.p.r = g.r
			if got := g.submits(); got != "gather_and_deposit" {
				t.Fatalf("submitted %q", got)
			}
			g.tick(3)
			g.clock = g.clock.Add(planRetry)
			g.p.Step()
			if due := g.p.Due(); due == tc.spent {
				t.Errorf("due = %v while resting", due)
			}
			g.clock = g.clock.Add(tc.rest - time.Second)
			if got := g.submits(); got != "" {
				t.Errorf("ran %q before the rest was over", got)
			}
			g.clock = g.clock.Add(2 * time.Second)
			if got := g.submits(); got != "gather_and_deposit" {
				t.Errorf("ran %q after the rest", got)
			}
			field := "stalled"
			if tc.spent {
				field = "spent"
			}
			if !slices.ContainsFunc(g.log.lines, func(l map[string]any) bool { return l["event"] == "task_finished" && l[field] == true }) {
				t.Errorf("task_finished does not carry %s: %v", field, g.log.lines)
			}
		})
	}
}

// With no hold there is no goal back-off to leave a stalled step alone.
func TestPlannerRestsAStalledStepBriefly(t *testing.T) {
	g := newGoalRig(t, `[{"template":"gather_and_deposit","item":"cobblestone","qty":4,"chest":{"x":1,"y":64,"z":2}}]`)
	g.r = NewRunner(func(Template) ([]skill.Skill, error) {
		return []skill.Skill{&shaftLike{fakeSkill: fakeSkill{name: "gather_and_deposit"}, stalled: true}}, nil
	}, g.act, func() belief.Snapshot { return g.snap }, time.Minute, g.log)
	g.r.now = func() time.Time { return g.clock }
	g.p.r = g.r
	if got := g.submits(); got != "gather_and_deposit" {
		t.Fatalf("submitted %q", got)
	}
	g.tick(3)
	if got := g.submits(); got != "" {
		t.Errorf("ran %q at once", got)
	}
	if !g.p.Due() {
		t.Error("a stalled step is no longer counted as work due")
	}
	g.clock = g.clock.Add(goalBackoff)
	if got := g.submits(); got != "gather_and_deposit" {
		t.Errorf("ran %q after the rest", got)
	}
}
