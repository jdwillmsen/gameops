package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	idBeef    int32 = 501
	idLeather int32 = 502
)

func init() {
	itemTable = append(itemTable,
		protocol.ItemEntry{Name: "minecraft:beef", RuntimeID: int16(idBeef)},
		protocol.ItemEntry{Name: "minecraft:leather", RuntimeID: int16(idLeather)},
	)
}

// herdSim is a pen of animals on the rig's server: a hit takes a point of
// health off the one hit and a dead one leaves beef behind, and a feed puts an
// adult in love and takes a wheat.
type herdSim struct {
	r    *rig
	ents []*belief.Entity
	hp   map[uint64]int

	hits, fed map[uint64]int
	acts      []*protocol.UseItemOnEntityTransactionData
	// deaf ignores every hit, and picky every feed.
	deaf, picky bool
	onHit       func(id uint64)
}

func cow(id uint64, x, z float32) belief.Entity {
	return belief.Entity{ID: id, Type: "minecraft:cow", Pos: mgl32.Vec3{x, 1, z}, FlagsKnown: true}
}

func newHerd(r *rig, animals ...belief.Entity) *herdSim {
	h := &herdSim{r: r, hp: map[uint64]int{}, hits: map[uint64]int{}, fed: map[uint64]int{}}
	for _, a := range animals {
		e := a
		h.ents = append(h.ents, &e)
		h.hp[e.ID] = 3
	}
	r.onWrite = func(pk packet.Packet) bool {
		tx, ok := pk.(*packet.InventoryTransaction)
		if !ok {
			return false
		}
		d, ok := tx.TransactionData.(*protocol.UseItemOnEntityTransactionData)
		if ok {
			h.acts = append(h.acts, d)
		}
		return ok
	}
	done := 0
	r.onTick = func() {
		for ; done < len(h.acts); done++ {
			h.apply(h.acts[done])
		}
	}
	return h
}

func (h *herdSim) apply(d *protocol.UseItemOnEntityTransactionData) {
	id := d.TargetEntityRuntimeID
	e := h.get(id)
	if e == nil {
		return
	}
	if d.ActionType == protocol.UseItemOnEntityActionInteract {
		h.fed[id]++
		if h.picky {
			return
		}
		e.InLove = true
		slot := int(d.HotBarSlot)
		h.r.give(slot, h.r.inv[slot].item, h.r.inv[slot].count-1)
		return
	}
	h.hits[id]++
	if h.onHit != nil {
		h.onHit(id)
	}
	if h.deaf {
		return
	}
	if h.hp[id]--; h.hp[id] == 0 {
		h.get(id).Health, h.get(id).HealthKnown = 0, true
		h.r.give(5, idBeef, h.r.have("beef")+2)
	}
}

func (h *herdSim) get(id uint64) *belief.Entity {
	for _, e := range h.ents {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func (h *herdSim) remove(id uint64) {
	for i, e := range h.ents {
		if e.ID == id {
			h.ents = append(h.ents[:i], h.ents[i+1:]...)
			return
		}
	}
}

func (h *herdSim) living() int {
	n := 0
	for _, e := range h.ents {
		if !e.HealthKnown || e.Health > 0 {
			n++
		}
	}
	return n
}

func (h *herdSim) guard() Option {
	return WithGuard(Guard{Each: func(f func(belief.Entity)) {
		for _, e := range h.ents {
			f(*e)
		}
	}})
}

// pen is x and z 4 to 14 on the rig's flat ground.
var pen = Area{Min: protocol.BlockPos{4, 1, 4}, Max: protocol.BlockPos{14, 1, 14}}

func tendRig(t *testing.T, animals ...belief.Entity) (*rig, *herdSim) {
	t.Helper()
	r := newRig(t, flatWorld(32), feetAt(2, 1, 2))
	return r, newHerd(r, animals...)
}

func runTend(t *testing.T, r *rig, h *herdSim, herd Herd) (*Tend, Status, error) {
	t.Helper()
	herd.Animal, herd.Area = "cow", pen
	sk := NewTend(r.world, r.self, herd, h.guard())
	if err := sk.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	st, err := r.run(sk, herdTicks+10)
	return sk, st, err
}

func tendReport(t *testing.T, sk *Tend) string {
	t.Helper()
	msg, ok := sk.Report()
	if !ok {
		t.Fatal("no report")
	}
	return msg
}

func TestTendFeedsTheAskedPairsAndNoYoung(t *testing.T) {
	calf := cow(9, 6.5, 6.5)
	calf.Baby = true
	r, h := tendRig(t, cow(1, 6.5, 8.5), cow(2, 9.5, 9.5), cow(3, 12.5, 6.5), calf)
	r.give(0, idWheat, 8)
	sk, st, err := runTend(t, r, h, Herd{Pairs: 1})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(h.fed) != 2 || h.fed[9] != 0 || sk.Progress() != 2 || r.have("wheat") != 6 {
		t.Fatalf("fed %v, progress %d, wheat %d", h.fed, sk.Progress(), r.have("wheat"))
	}
	if len(h.hits) != 0 {
		t.Fatalf("hit %v on a breeding task", h.hits)
	}
}

func TestTendDoesNotFeedALoneAdult(t *testing.T) {
	r, h := tendRig(t, cow(1, 8.5, 8.5))
	r.give(0, idWheat, 8)
	_, st, err := runTend(t, r, h, Herd{Pairs: 2})
	if st != Done || err != nil || len(h.fed) != 0 {
		t.Fatalf("status %v, err %v, fed %v", st, err, h.fed)
	}
}

func TestTendCullsOnlyDownToTheNumberKept(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5), cow(4, 12.5, 12.5), cow(5, 6.5, 12.5))
	sk, st, err := runTend(t, r, h, Herd{Cull: 8, Keep: 3})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if h.living() != 3 || sk.Progress() != 2 {
		t.Fatalf("%d left, progress %d", h.living(), sk.Progress())
	}
	if msg := tendReport(t, sk); msg != "fed 0, culled 2, kept 3 adults" {
		t.Fatalf("report %q", msg)
	}
}

// The floor holds whatever is asked: a keep of nothing is still a pair.
func TestTendNeverKillsTheLastPair(t *testing.T) {
	calf := cow(3, 9.5, 9.5)
	calf.Baby = true
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), calf)
	_, st, err := runTend(t, r, h, Herd{Cull: 8, Keep: 0})
	if st != Done || err != nil || len(h.hits) != 0 {
		t.Fatalf("status %v, err %v, hits %v", st, err, h.hits)
	}
}

// Young, unannounced, claimed and bred animals, and one outside the pen, are
// never hit, though all but the first two count as adults.
func TestTendSparesWhatIsNotItsToKill(t *testing.T) {
	with := func(id uint64, x float32, set func(*belief.Entity)) belief.Entity {
		e := cow(id, x, 6.5)
		set(&e)
		return e
	}
	r, h := tendRig(t,
		with(1, 5.5, func(e *belief.Entity) { e.Baby = true }),
		with(2, 6.5, func(e *belief.Entity) { e.FlagsKnown = false }),
		with(3, 7.5, func(e *belief.Entity) { e.CustomName = "Daisy" }),
		with(4, 8.5, func(e *belief.Entity) { e.Tamed = true }),
		with(5, 9.5, func(e *belief.Entity) { e.Leashed = true }),
		with(6, 10.5, func(e *belief.Entity) { e.Saddled = true }),
		with(7, 11.5, func(e *belief.Entity) { e.Owner = 4 }),
		with(8, 12.5, func(e *belief.Entity) { e.InLove = true }),
		cow(9, 20.5, 6.5),
		belief.Entity{ID: 10, Type: "minecraft:sheep", Pos: mgl32.Vec3{8.5, 1, 10.5}, FlagsKnown: true},
		cow(11, 13.5, 12.5),
	)
	_, st, err := runTend(t, r, h, Herd{Cull: 8, Keep: 2})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(h.hits) != 1 || h.hits[11] != 3 {
		t.Fatalf("hits %v, want only cow 11", h.hits)
	}
}

// The count is taken before every hit, so a pen thinned meanwhile is left be.
func TestTendStopsWhenSomeoneElseThinsThePen(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	h.onHit = func(id uint64) {
		for _, e := range h.ents {
			if e.ID != id {
				h.remove(e.ID)
				return
			}
		}
	}
	sk, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	total := 0
	for _, n := range h.hits {
		total += n
	}
	if total != 1 || len(h.ents) != 2 || sk.Progress() != 0 {
		t.Fatalf("hits %v, %d left, progress %d", h.hits, len(h.ents), sk.Progress())
	}
}

func TestTendGivesUpOnAnAnimalThatWillNotDie(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	h.deaf = true
	sk, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil || sk.Progress() != 0 {
		t.Fatalf("status %v, err %v, progress %d", st, err, sk.Progress())
	}
	for id, n := range h.hits {
		if n > herdSwings {
			t.Errorf("hit %d %d times", id, n)
		}
	}
}

func TestTendStopsFeedingAnimalsThatRefuse(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5), cow(4, 12.5, 12.5), cow(5, 6.5, 12.5), cow(6, 12.5, 6.5))
	h.picky = true
	r.give(0, idWheat, 8)
	sk, st, err := runTend(t, r, h, Herd{Pairs: 1})
	if st != Done || err != nil || sk.Progress() != 0 {
		t.Fatalf("status %v, err %v, progress %d", st, err, sk.Progress())
	}
	if len(h.acts) != herdAttempts {
		t.Fatalf("tried %d feeds, want %d", len(h.acts), herdAttempts)
	}
}

func TestTendFailsWhenItCanOnlyFeedAndHasNoFeed(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5))
	_, st, err := runTend(t, r, h, Herd{Pairs: 1})
	if st != Failed || err == nil || !strings.Contains(err.Error(), "no wheat") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestTendCullsWithoutFeed(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	sk, st, err := runTend(t, r, h, Herd{Pairs: 1, Cull: 1, Keep: 2})
	if st != Done || err != nil || h.living() != 2 {
		t.Fatalf("status %v, err %v, %d left", st, err, h.living())
	}
	if msg := tendReport(t, sk); !strings.Contains(msg, "no feed") {
		t.Fatalf("report %q", msg)
	}
}

// A wall the unit cannot pass or hit across ends the run, not the task budget.
func TestTendEndsWhenTheAnimalsCannotBeReached(t *testing.T) {
	t.Parallel()
	r, h := tendRig(t, cow(1, 8.5, 8.5), cow(2, 9.5, 9.5), cow(3, 10.5, 10.5))
	for x := int32(3); x <= 15; x++ {
		for z := int32(3); z <= 15; z++ {
			if x == 3 || x == 15 || z == 3 || z == 15 {
				r.world.fill("stone", x, 1, z, x, 3, z)
			}
		}
	}
	sk, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil || sk.Progress() != 0 || len(h.hits) != 0 {
		t.Fatalf("status %v, err %v, hits %v", st, err, h.hits)
	}
}

func TestTendRefusesAPenFarAway(t *testing.T) {
	r, h := tendRig(t)
	far := Area{Min: protocol.BlockPos{200, 1, 200}, Max: protocol.BlockPos{210, 1, 210}}
	sk := NewTend(r.world, r.self, Herd{Animal: "cow", Area: far, Pairs: 1}, h.guard())
	if err := sk.Ready(r.self()); err == nil {
		t.Fatal("started toward a pen 280 blocks off")
	}
}

func TestHerdStoreDepositsOnlyWhatWasGained(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	r.world[chestPos] = "chest"
	r.give(5, idBeef, 4)
	tend, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	store := NewHerdStore(r.world, r.self, chestPos, tend)
	if st, err := r.run(store, 600); st != Done || err != nil {
		t.Fatalf("store: status %v, err %v", st, err)
	}
	if got := r.stored(chestPos, idBeef); got != 2 || r.have("beef") != 4 {
		t.Fatalf("stored %d, kept %d", got, r.have("beef"))
	}
	if msg, _ := store.(*HerdStore).Report(); msg != "fed 0, culled 1" {
		t.Fatalf("report %q", msg)
	}
}

// A hit throws an animal a block into the air, which is not leaving the pen.
func TestTendFinishesAnAnimalKnockedIntoTheAir(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	h.onHit = func(id uint64) { h.get(id).Pos[1] = 2.1 }
	sk, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	if st != Done || err != nil || sk.Progress() != 1 || h.living() != 2 {
		t.Fatalf("status %v, err %v, progress %d, %d left", st, err, sk.Progress(), h.living())
	}
}

func startTend(t *testing.T, r *rig, h *herdSim, herd Herd, opts ...Option) *Tend {
	t.Helper()
	herd.Animal, herd.Area = "cow", pen
	sk := NewTend(r.world, r.self, herd, append(opts, h.guard())...)
	if err := sk.Ready(r.self()); err != nil {
		t.Fatal(err)
	}
	return sk
}

// steps runs the skill until ok or it ends, failing after most ticks.
func steps(t *testing.T, r *rig, sk *Tend, most int, ok func() bool) {
	t.Helper()
	for range most {
		if ok() {
			return
		}
		if st, err := sk.Step(context.Background(), r); st != Running {
			t.Fatalf("ended early: %v, %v", st, err)
		}
	}
	t.Fatalf("not reached in %d ticks", most)
}

func TestTendStopsAtItsTimeLimit(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 2})
	sk.tick = herdTicks
	st, err := r.run(sk, 2)
	if st != Done || err != nil || len(h.hits) != 0 {
		t.Fatalf("status %v, err %v, hits %v", st, err, h.hits)
	}
	if msg := tendReport(t, sk); !strings.Contains(msg, "ran out of time") {
		t.Fatalf("report %q", msg)
	}
}

// An animal that keeps running is given up on long before the run's own limit.
func TestTendGivesUpTheChase(t *testing.T) {
	r, h := tendRig(t, cow(1, 8.5, 8.5), cow(2, 9.5, 9.5), cow(3, 10.5, 10.5))
	flee := r.onTick
	r.onTick = func() {
		flee()
		// Always the far side of the pen from where the unit stands.
		x := float32(13.5)
		if r.Pose().Feet.X() > 9 {
			x = 4.5
		}
		for _, e := range h.ents {
			e.Pos[0] = x
		}
	}
	log := &capture{}
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 2}, WithLogger(log))
	gaveUp := func() bool {
		for _, l := range log.lines {
			if l.event == "tend_skip" && l.fields["reason"] == "could not catch it" {
				return true
			}
		}
		return false
	}
	steps(t, r, sk, herdChaseTicks+20, gaveUp)
}

// A count short of what stands there has to say what it left out.
func TestTendLogsWhatItLeftOutOfTheCount(t *testing.T) {
	calf := cow(3, 8.5, 8.5)
	calf.Baby = true
	untold := cow(4, 9.5, 9.5)
	untold.FlagsKnown = false
	body := cow(5, 10.5, 10.5)
	body.Health, body.HealthKnown = 0, true
	sheep := cow(7, 7.5, 7.5)
	sheep.Type = "minecraft:sheep"
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 12.5, 12.5), calf, untold, body, cow(6, 20.5, 8.5), sheep)
	log := &capture{}
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 8}, WithLogger(log))
	if st, err := r.run(sk, herdTicks); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	want := map[string]any{"seen": 6, "in_area": 5, "adults": 2, "young": 1, "no_flags": 1, "dead": 1}
	for _, l := range log.lines {
		if l.event != "tend_done" {
			continue
		}
		for k, v := range want {
			if l.fields[k] != v {
				t.Errorf("%s is %v, want %v", k, l.fields[k], v)
			}
		}
		return
	}
	t.Fatal("no tend_done logged")
}

// A player may claim the animal the unit is already walking to.
func TestTendSparesAnAnimalNamedMidChase(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 2})
	steps(t, r, sk, 3, func() bool { return sk.target == 1 })
	h.get(1).CustomName = "Daisy"
	st, err := r.run(sk, herdTicks)
	if st != Done || err != nil || h.hits[1] != 0 || sk.Progress() != 1 {
		t.Fatalf("status %v, err %v, hits %v, progress %d", st, err, h.hits, sk.Progress())
	}
}

// A fight takes the unit away and changes what it holds; the cull goes on.
func TestTendResumesAfterAnInterruption(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 2})
	steps(t, r, sk, 200, func() bool { return h.hits[1] > 0 })
	r.held = -1
	sk.Resume()
	st, err := r.run(sk, herdTicks)
	if st != Done || err != nil || sk.Progress() != 1 {
		t.Fatalf("status %v, err %v, progress %d", st, err, sk.Progress())
	}
	if r.held < 0 {
		t.Fatal("hit on without taking the weapon again")
	}
}

// An animal that unloads under the unit's blows was not seen to die.
func TestTendDoesNotCountAnAnimalItLostSightOf(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5), cow(4, 12.5, 12.5))
	h.onHit = func(id uint64) {
		if id == 1 {
			h.remove(id)
		}
	}
	sk, st, err := runTend(t, r, h, Herd{Cull: 1, Keep: 2})
	// It may well be dead, so it still uses up the cull asked for.
	if st != Done || err != nil || sk.Progress() != 0 || h.living() != 3 {
		t.Fatalf("status %v, err %v, progress %d, %d left", st, err, sk.Progress(), h.living())
	}
	if msg := tendReport(t, sk); msg != "fed 0, culled 0, lost sight of 1" {
		t.Fatalf("report %q", msg)
	}
}

// Left out of the choice, not walked up to and then dropped.
func TestTendDoesNotGoToASaddledAnimalToFeedIt(t *testing.T) {
	saddled := cow(1, 6.5, 6.5)
	saddled.Saddled = true
	r, h := tendRig(t, saddled, cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	r.give(0, idWheat, 8)
	log := &capture{}
	sk := startTend(t, r, h, Herd{Pairs: 1}, WithLogger(log))
	st, err := r.run(sk, herdTicks)
	if st != Done || err != nil || h.fed[1] != 0 || len(h.fed) != 2 {
		t.Fatalf("status %v, err %v, fed %v", st, err, h.fed)
	}
	for _, l := range log.lines {
		if l.event == "tend_skip" {
			t.Fatalf("went after it and gave up: %v", l.fields)
		}
	}
}

// A player may saddle the animal the unit is already walking to.
func TestTendDoesNotFeedAnAnimalSaddledMidChase(t *testing.T) {
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 8.5, 8.5), cow(3, 10.5, 10.5))
	r.give(0, idWheat, 8)
	sk := startTend(t, r, h, Herd{Pairs: 1})
	steps(t, r, sk, 3, func() bool { return sk.target == 1 })
	h.get(1).Saddled = true
	st, err := r.run(sk, herdTicks)
	if st != Done || err != nil || h.fed[1] != 0 || len(h.fed) != 2 {
		t.Fatalf("status %v, err %v, fed %v", st, err, h.fed)
	}
}

func countField(t *testing.T, fields map[string]any, key string) int {
	t.Helper()
	v, ok := fields[key].(int)
	if !ok {
		t.Fatalf("%s is %T, want int", key, fields[key])
	}
	return v
}

// Each pick has to say what it left out, or a later lab run cannot tell a
// stray from a calf, a name tag, a body or an animal whose age was never sent.
func TestTendLogsEachCount(t *testing.T) {
	calf := cow(3, 8.5, 8.5)
	calf.Baby = true
	untold := cow(4, 9.5, 9.5)
	untold.FlagsKnown = false
	named := cow(5, 10.5, 10.5)
	named.CustomName = "Daisy"
	body := cow(7, 11.5, 11.5)
	body.Health, body.HealthKnown = 0, true
	r, h := tendRig(t, cow(1, 6.5, 6.5), cow(2, 12.5, 12.5), calf, untold, named, cow(6, 20.5, 8.5), body)
	log := &capture{}
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 8}, WithLogger(log))
	if st, err := r.run(sk, herdTicks); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	want := map[string]any{"seen": 7, "adults": 3, "young": 1, "named": 1, "outside": 1, "unknown_age": 1, "dead": 1}
	n := 0
	for _, l := range log.lines {
		if l.event != "tend_count" {
			continue
		}
		n++
		for k, v := range want {
			if l.fields[k] != v {
				t.Errorf("count %d: %s is %v, want %v", n, k, l.fields[k], v)
			}
		}
		seen := countField(t, l.fields, "seen")
		sum := countField(t, l.fields, "adults") + countField(t, l.fields, "young") +
			countField(t, l.fields, "unknown_age") + countField(t, l.fields, "dead") +
			countField(t, l.fields, "outside")
		if seen != sum {
			t.Errorf("count %d: seen %d, parts sum to %d", n, seen, sum)
		}
	}
	if n == 0 {
		t.Fatal("no tend_count logged")
	}
}

// A chase tallies every tick; that must not write a count line each time.
func TestTendChaseDoesNotLogACountEachTick(t *testing.T) {
	r, h := tendRig(t, cow(1, 8.5, 8.5), cow(2, 9.5, 9.5), cow(3, 10.5, 10.5))
	flee := r.onTick
	r.onTick = func() {
		flee()
		x := float32(13.5)
		if r.Pose().Feet.X() > 9 {
			x = 4.5
		}
		for _, e := range h.ents {
			e.Pos[0] = x
		}
	}
	log := &capture{}
	sk := startTend(t, r, h, Herd{Cull: 1, Keep: 2}, WithLogger(log))
	gaveUp := func() bool {
		for _, l := range log.lines {
			if l.event == "tend_skip" && l.fields["reason"] == "could not catch it" {
				return true
			}
		}
		return false
	}
	steps(t, r, sk, herdChaseTicks+20, gaveUp)
	counts := 0
	for _, l := range log.lines {
		if l.event == "tend_count" {
			counts++
		}
	}
	if counts == 0 {
		t.Fatal("no tend_count logged")
	}
	if counts >= herdChaseTicks {
		t.Fatalf("%d tend_count lines over a chase of %d ticks", counts, herdChaseTicks)
	}
}
