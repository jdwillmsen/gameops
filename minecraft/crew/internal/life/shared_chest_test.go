package life

import (
	"context"
	"math/rand"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// sharedChest gives one unit at a time a turn.
type sharedChest struct{ holder *queued }

// queued is a hurried visit to a shared chest: it waits five seconds for a
// turn, as the withdrawal does, and holds one for ten.
type queued struct {
	visit
	chest        *sharedChest
	waited, held int
}

func (q *queued) Step(_ context.Context, a skill.Actuator) (skill.Status, error) {
	switch {
	case q.chest.holder == nil:
		q.chest.holder = q
	case q.chest.holder != q:
		if q.waited++; q.waited >= 100 {
			return skill.Failed, skill.ErrNoTurn
		}
		return skill.Running, q.r.l.still(a)
	}
	if q.held++; q.held < 200 {
		return skill.Running, q.r.l.still(a)
	}
	q.chest.holder = nil
	q.stock()
	return skill.Done, nil
}

func (q *queued) Stop(skill.Actuator) {
	if q.chest.holder == q {
		q.chest.holder = nil
	}
}

func (q *queued) Ready(belief.Snapshot) error { return nil }

// A whole crew restarted together arrives at its kit chest at once.
func TestACrowdAtOneKitChestIsServedPromptly(t *testing.T) {
	const units = 26
	chest := &sharedChest{}
	rigs := make([]*rig, units)
	for i := range rigs {
		r, _ := kitRig(t)
		r.l.rng = rand.New(rand.NewSource(int64(i)))
		r.l.makeKit = func(bool, int) skill.Skill {
			return &queued{visit: visit{r: r, stock: func() { r.give(0, idStoneSwrd, 1); r.give(1, idBread, 6) }}, chest: chest}
		}
		rigs[i] = r
	}
	done := map[int]bool{}
	// The turns alone come to 5200 ticks.
	const bound = 2 * 5200
	for tick := 1; len(done) < units; tick++ {
		if tick > bound {
			t.Fatalf("%d of %d units served after %d ticks", len(done), units, bound)
		}
		for i, r := range rigs {
			r.step()
			if !done[i] && r.logged("kit_restocked") {
				done[i] = true
				t.Logf("unit %d served at tick %d", len(done), tick)
			}
		}
	}
}

// visitsIn counts the visits started while every one finds no turn.
func visitsIn(r *rig, ticks int, made *int) int {
	r.run(ticks)
	return *made
}

func TestNoTurnAtTheFoodChestIsTriedAgainSoon(t *testing.T) {
	r, _ := foodRig(t, 6)
	made := 0
	r.l.makeFood = func() skill.Skill {
		made++
		return &visit{r: r, ticks: 3, failure: skill.ErrNoTurn}
	}
	// The first misses come back within seconds, never a rush.
	if n := visitsIn(r, 1200, &made); n < 4 || n > 16 {
		t.Fatalf("%d visits in the first minute", n)
	}
}

func TestNoTurnAtTheInventoryChestIsTriedAgainSoon(t *testing.T) {
	r, stubs := invRig(t, chestAt())
	made := 0
	r.l.makeDeposit = func(m inventory.Move) skill.Skill {
		made++
		d := &depositStub{r: r, move: m, ticks: 3, failure: skill.ErrNoTurn}
		*stubs = append(*stubs, d)
		return d
	}
	r.fillWithLoot(33)
	if n := visitsIn(r, 1200, &made); n < 4 || n > 16 {
		t.Fatalf("%d visits in the first minute", n)
	}
}

// A chest that stays unavailable must not keep pulling a hungry unit off its
// task, and the retries must not fill the log.
func TestABusyFoodChestIsLeftLongerAndLoggedOnce(t *testing.T) {
	r, _ := foodRig(t, 6)
	made := 0
	r.l.makeFood = func() skill.Skill {
		made++
		return &visit{r: r, ticks: 3, failure: skill.ErrNoTurn}
	}
	r.run(kitSettleTicks + 1800)
	early := made
	r.run(2400)
	later := made - early
	if later > 3 {
		t.Fatalf("%d visits in the later two minutes after %d earlier, want a longer wait", later, early)
	}
	if n := r.times("food_no_turn"); n != 1 {
		t.Fatalf("food_no_turn lines = %d, want 1; log = %+v", n, r.log.lines)
	}
}

func TestABusyInventoryChestIsLeftLongerAndLoggedOnce(t *testing.T) {
	r, stubs := invRig(t, chestAt())
	made := 0
	r.l.makeDeposit = func(m inventory.Move) skill.Skill {
		made++
		d := &depositStub{r: r, move: m, ticks: 3, failure: skill.ErrNoTurn}
		*stubs = append(*stubs, d)
		return d
	}
	r.fillWithLoot(33)
	r.run(1800)
	early := made
	r.run(2400)
	later := made - early
	if later > 3 {
		t.Fatalf("%d visits in the later two minutes after %d earlier, want a longer wait", later, early)
	}
	if n := r.times("inv_no_turn"); n != 1 {
		t.Fatalf("inv_no_turn lines = %d, want 1; log = %+v", n, r.log.lines)
	}
}

type dropGate struct{ abandoned int }

func (d *dropGate) Visit(chestclaim.Pos) chestgate.Visit { return dropVisit{} }
func (d *dropGate) Keeps(string) bool                    { return false }
func (d *dropGate) Gone(chestclaim.Pos)                  {}
func (d *dropGate) Abandon()                             { d.abandoned++ }

type dropVisit struct{}

func (dropVisit) Poll() (chestgate.State, map[string]int, error) {
	return chestgate.Pending, nil, nil
}
func (dropVisit) Lapsed() bool        { return false }
func (dropVisit) End(chestgate.Usage) {}

type gatedAct struct {
	skill.Actuator
	g chestgate.Gate
}

func (g gatedAct) ChestGate() chestgate.Gate { return g.g }

func TestResetGivesUpDroppedChestVisits(t *testing.T) {
	r, _ := kitRig(t)
	g := &dropGate{}
	if err := r.l.Tend(context.Background(), gatedAct{r.a, g}, r.tracker.Snapshot()); err != nil {
		t.Fatal(err)
	}
	r.l.Reset()
	if g.abandoned != 1 {
		t.Fatalf("Reset abandoned %d times, want 1", g.abandoned)
	}
}
