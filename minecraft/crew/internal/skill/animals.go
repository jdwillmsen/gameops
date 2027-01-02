package skill

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// livestock is every animal the unit tends: what breeds it and what killing
// one leaves behind.
var livestock = map[string]struct{ feed, yield []string }{
	"cow":   {feed: []string{"wheat"}, yield: []string{"beef", "cooked_beef", "leather"}},
	"sheep": {feed: []string{"wheat"}, yield: append([]string{"mutton", "cooked_mutton"}, woolNames()...)},
	"pig":   {feed: []string{"carrot", "potato", "beetroot"}, yield: []string{"porkchop", "cooked_porkchop"}},
	"chicken": {
		feed:  []string{"wheat_seeds", "beetroot_seeds", "melon_seeds", "pumpkin_seeds"},
		yield: []string{"chicken", "cooked_chicken", "feather"},
	},
}

func woolNames() []string {
	colours := strings.Fields("white orange magenta light_blue yellow lime pink gray light_gray cyan purple blue brown green red black")
	for i, c := range colours {
		colours[i] = c + "_wool"
	}
	return colours
}

// IsLivestock says whether the unit can tend an animal of that kind.
func IsLivestock(kind string) bool {
	_, ok := livestock[kind]
	return ok
}

// MinHerd is the fewest adults a cull ever leaves: a breeding pair.
const MinHerd = 2

const (
	// herdTicks ends a run whatever is left to do: three minutes.
	herdTicks = 3600
	// herdChaseTicks is the most one animal is pursued for one act.
	herdChaseTicks = 400
	// herdSwings bounds the hits on one animal: ten bare-fisted kill any of
	// these, and one the server is ignoring must not be hit for ever.
	herdSwings = 16
	// herdSwingEvery is the ticks between hits; a mob hurt a moment ago takes
	// no damage.
	herdSwingEvery = 12
	// herdSelectTicks lets the server see the held item change.
	herdSelectTicks = 2
	// herdFedTicks is how long the server has to show that a feed took.
	herdFedTicks = 40
	// herdPickupTicks covers a drop's pickup delay.
	herdPickupTicks = 40
	// herdAttempts caps the feeds tried for each pair asked for.
	herdAttempts = 4
	// herdAirborne is how far over the box an animal still counts: a hit
	// throws one a little more than a block up.
	herdAirborne = 2
	// herdFar is how far from its pen a unit may be when the task starts; a
	// longer trek is goto's job.
	herdFar = 64
)

// Herd is what to do with one kind of animal inside one box. Only animals
// standing in the box are counted or touched.
type Herd struct {
	Animal string
	Area   Area
	// Pairs is how many pairs to feed, Cull how many adults to kill at most.
	Pairs, Cull int
	// Keep is the adults a cull leaves in the box, never under MinHerd.
	Keep int
}

type herdPhase int

const (
	hdPick herdPhase = iota
	hdFeed
	hdConfirm
	hdCull
	hdPickup
)

// Tend breeds the farm animals in a pen and culls the surplus. It never hits
// a young, fed, named, tamed, leashed or saddled animal, never hits one while
// the adults it can see are no more than the number to keep, and ends on its
// own when the work, the animals or the time run out.
type Tend struct {
	world path.Blocks
	self  func() belief.Snapshot
	each  func(func(belief.Entity))
	herd  Herd
	log   Logger

	phase  herdPhase
	target uint64
	nav    *navigator
	navTo  protocol.BlockPos
	navAt  int
	// beside says the walk is to a cell next to the target's, not onto it.
	beside bool
	tick   int
	wait   int
	swings int
	// chased counts the ticks spent on the current target.
	chased int
	held   bool

	// done holds the animals this run is finished with, fed or given up on.
	done     map[uint64]bool
	fed      int
	attempts int
	killed   int
	// lost counts animals that vanished under the unit's blows without being
	// seen to die: they may be dead, so they use up the cull all the same.
	lost   int
	before int
	last   mgl32.Vec3
	noFeed bool
	spare  string
	start  map[string]int
	// counted is the last tend_count of this run, so a later pick logs only
	// when the numbers have changed.
	counted   bool
	lastCount tally
}

// NewTend tends the herd. It needs the entity source of a Guard.
func NewTend(world path.Blocks, self func() belief.Snapshot, herd Herd, opts ...Option) *Tend {
	var o options
	for _, f := range opts {
		f(&o)
	}
	herd.Keep = max(herd.Keep, MinHerd)
	t := &Tend{world: world, self: self, herd: herd, log: o.log, done: map[uint64]bool{}}
	if o.guard != nil {
		t.each = o.guard.Each
	}
	return t
}

func (t *Tend) Name() string { return "tend_animals" }

// Progress counts the animals fed and killed.
func (t *Tend) Progress() int { return t.fed + t.killed }

// Report says what the run did.
func (t *Tend) Report() (string, bool) {
	msg := fmt.Sprintf("fed %d, culled %d", t.fed, t.killed)
	if t.noFeed {
		msg += ", no feed on the hotbar"
	}
	if t.lost > 0 {
		msg += fmt.Sprintf(", lost sight of %d", t.lost)
	}
	if t.spare != "" {
		msg += ", " + t.spare
	}
	return msg, true
}

func (t *Tend) Ready(s belief.Snapshot) error {
	if t.each == nil {
		return errors.New("no entity source")
	}
	if !IsLivestock(t.herd.Animal) {
		return errors.New("not an animal the unit tends")
	}
	if err := overworld(s); err != nil {
		return err
	}
	a := t.herd.Area
	dx := outside(float64(s.Position[0]), float64(a.Min.X()), float64(a.Max.X())+1)
	dz := outside(float64(s.Position[2]), float64(a.Min.Z()), float64(a.Max.Z())+1)
	if math.Hypot(dx, dz) > herdFar {
		return errors.New("the pen is too far off; send the unit there first")
	}
	return nil
}

func outside(v, lo, hi float64) float64 { return max(lo-v, v-hi, 0) }

// Resume plans the walk again and takes the item in hand again.
func (t *Tend) Resume() { t.nav, t.beside, t.held = nil, false, false }

func (t *Tend) inPen(p mgl32.Vec3) bool {
	a := t.herd.Area
	x, z := float64(p.X()), float64(p.Z())
	return outside(x, float64(a.Min.X()), float64(a.Max.X())+1) == 0 &&
		outside(z, float64(a.Min.Z()), float64(a.Max.Z())+1) == 0 &&
		outside(float64(p.Y()), float64(a.Min.Y())-1, float64(a.Max.Y())+herdAirborne) == 0
}

// tally is every animal of the herd's kind the unit lists: the adults in the
// pen, and why each of the others is not one.
type tally struct {
	seen, inArea, outside, young, named, noFlags, dead int
	adults                                             []belief.Entity
}

func (t *Tend) tally() tally {
	var n tally
	t.each(func(e belief.Entity) {
		if !sameType(e.Type, t.herd.Animal) {
			return
		}
		n.seen++
		if !t.inPen(e.Pos) {
			n.outside++
			return
		}
		n.inArea++
		if e.CustomName != "" {
			n.named++
		}
		switch {
		// Without its flags an animal may be a young one, so it is not counted.
		case !e.FlagsKnown:
			n.noFlags++
		case e.Baby:
			n.young++
		case e.HealthKnown && e.Health <= 0:
			n.dead++
		default:
			n.adults = append(n.adults, e)
		}
	})
	return n
}

// logCount writes the pick's count when it is new to this run. current()
// tallies every tick of a chase, which must not become a line a tick.
func (t *Tend) logCount(n tally) {
	if t.log == nil {
		return
	}
	adults := len(n.adults)
	if t.counted && t.lastCount.seen == n.seen && len(t.lastCount.adults) == adults &&
		t.lastCount.young == n.young && t.lastCount.named == n.named &&
		t.lastCount.outside == n.outside && t.lastCount.noFlags == n.noFlags &&
		t.lastCount.dead == n.dead {
		return
	}
	t.counted, t.lastCount = true, n
	// A short count looks the same from outside until the pick that acted on
	// it is written down: young, named, walked out, dead, or age never sent.
	t.log.Info("tend_count", map[string]any{"animal": t.herd.Animal,
		"seen": n.seen, "adults": adults, "young": n.young, "named": n.named,
		"outside": n.outside, "unknown_age": n.noFlags, "dead": n.dead})
}

// adults lists the grown, living animals of the herd's kind in the pen.
func (t *Tend) adults() []belief.Entity { return t.tally().adults }

// somebodys says an animal has been claimed by a player.
func somebodys(e belief.Entity) bool {
	return e.CustomName != "" || e.Tamed || e.Saddled || e.Leashed || e.Owner != 0
}

// nearest picks the closest animal that passes ok.
func nearest(list []belief.Entity, from mgl32.Vec3, ok func(belief.Entity) bool) (belief.Entity, bool) {
	var best belief.Entity
	found, bestD := false, float32(math.MaxFloat32)
	for _, e := range list {
		if d := e.Pos.Sub(from).LenSqr(); ok(e) && d < bestD {
			best, bestD, found = e, d, true
		}
	}
	return best, found
}

// current is the target if it is still an adult in the pen.
func (t *Tend) current() (belief.Entity, bool) {
	list := t.adults()
	if i := slices.IndexFunc(list, func(e belief.Entity) bool { return e.ID == t.target }); i >= 0 {
		return list[i], true
	}
	return belief.Entity{}, false
}

func (t *Tend) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	s := t.self()
	if err := overworld(s); err != nil {
		return Failed, err
	}
	if t.start == nil {
		t.start = map[string]int{}
		for _, name := range livestock[t.herd.Animal].yield {
			t.start[name] = count(s, name)
		}
	}
	t.tick++
	if t.tick > herdTicks {
		t.spare = "ran out of time"
		return t.finish(a)
	}
	switch t.phase {
	case hdFeed:
		return t.feed(a, s)
	case hdConfirm:
		return t.confirm(a, s)
	case hdCull:
		return t.cull(a, s)
	case hdPickup:
		return t.pickup(a)
	}
	return t.pick(a, s)
}

// pick chooses the next animal to feed, then the next to cull.
func (t *Tend) pick(a Actuator, s belief.Snapshot) (Status, error) {
	n := t.tally()
	t.logCount(n)
	list := n.adults
	from := a.Pose().Feet
	// One fed animal breeds nothing, so a pair is only started with two to
	// hand, and finished once started.
	// Using feed on a saddled animal may mount it instead.
	ready := func(e belief.Entity) bool { return !t.done[e.ID] && !e.InLove && !e.Saddled }
	if t.fed < 2*t.herd.Pairs && t.attempts < herdAttempts*t.herd.Pairs && !t.noFeed {
		spare := 0
		for _, e := range list {
			if ready(e) {
				spare++
			}
		}
		if e, ok := nearest(list, from, ready); ok && (spare >= 2 || t.fed%2 == 1) {
			if _, ok := t.food(s); !ok {
				t.noFeed = true
				return t.still(a)
			}
			t.aim(hdFeed, e)
			return t.still(a)
		}
	}
	if t.killed+t.lost < t.herd.Cull {
		if len(list) <= t.herd.Keep {
			t.spare = fmt.Sprintf("kept %d adults", len(list))
		} else if e, ok := nearest(list, from, func(e belief.Entity) bool {
			return !t.done[e.ID] && !e.InLove && !somebodys(e)
		}); ok {
			t.aim(hdCull, e)
			return t.still(a)
		} else {
			t.spare = "no animal free to cull"
		}
	}
	return t.finish(a)
}

func (t *Tend) aim(phase herdPhase, e belief.Entity) {
	t.phase, t.target, t.last = phase, e.ID, e.Pos
	t.nav, t.beside, t.held, t.wait, t.swings, t.chased = nil, false, false, 0, 0, 0
}

// drop gives up on the target and picks another.
func (t *Tend) drop(a Actuator, why string) (Status, error) {
	t.done[t.target] = true
	t.phase, t.nav = hdPick, nil
	if t.log != nil {
		t.log.Info("tend_skip", map[string]any{"animal": t.herd.Animal, "reason": why})
	}
	return t.still(a)
}

func (t *Tend) finish(a Actuator) (Status, error) {
	if t.Progress() == 0 && t.noFeed && t.herd.Cull == 0 {
		return Failed, fmt.Errorf("no %s on the hotbar", strings.Join(livestock[t.herd.Animal].feed, " or "))
	}
	if t.log != nil {
		report, _ := t.Report()
		// A short count looks the same from outside whether an animal is
		// young, has walked out or was never listed.
		n := t.tally()
		t.log.Info("tend_done", map[string]any{"animal": t.herd.Animal, "report": report,
			"seen": n.seen, "in_area": n.inArea, "adults": len(n.adults),
			"young": n.young, "no_flags": n.noFlags, "dead": n.dead})
	}
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return Failed, err
	}
	return Done, nil
}

func (t *Tend) still(a Actuator) (Status, error) {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}

// food is the first stack on the hotbar the animal breeds on.
func (t *Tend) food(s belief.Snapshot) (belief.Item, bool) {
	for _, name := range livestock[t.herd.Animal].feed {
		for _, it := range s.Inventory {
			if it.Name == name && it.Slot < 9 {
				return it, true
			}
		}
	}
	return belief.Item{}, false
}

// weapon is what the unit hits with: a sword, else an axe, else a bare hand,
// which spares whatever tool it carries.
func weapon(s belief.Snapshot) (int, belief.Item) {
	for _, kind := range []string{"sword", "axe"} {
		for _, it := range s.Inventory {
			if it.Slot < 9 && hasSuffix(it.Name, kind) {
				return it.Slot, it
			}
		}
	}
	var used [9]belief.Item
	for _, it := range s.Inventory {
		if it.Slot < 9 {
			used[it.Slot] = it
		}
	}
	for i, it := range used {
		if it.Name == "" {
			return i, belief.Item{}
		}
	}
	return 0, used[0]
}

// reach walks to within arm's length of the animal. It reports arrived having
// sent nothing; otherwise it has sent the tick's input, or given up.
func (t *Tend) reach(a Actuator, e belief.Entity) (arrived bool, st Status, err error) {
	p := a.Pose()
	t.chased++
	if t.chased > herdChaseTicks {
		st, err = t.drop(a, "could not catch it")
		return false, st, err
	}
	if horizontal(p.Feet, e.Pos) <= entityReach && math.Abs(float64(p.Feet.Y()-e.Pos.Y())) <= 2 {
		t.nav, t.beside = nil, false
		return true, Running, nil
	}
	cell := cellOf(e.Pos)
	if t.nav == nil || (cell != t.navTo && t.tick-t.navAt >= entityReplan && !t.nav.holds(cell)) {
		t.nav, t.navTo, t.navAt, t.beside = newNavigator(t.world, cell, entityStand), cell, t.tick, false
	}
	st, err = t.nav.step(a)
	var te tickError
	switch {
	case errors.As(err, &te):
		return false, Failed, te.err
	case st == Running:
		return false, Running, nil
	case st == Done:
		t.nav = nil
		st, err = t.still(a)
		return false, st, err
	}
	// An animal behind a fence cannot be walked onto but may be within reach
	// of the cell beside it.
	if !t.beside {
		if next, ok := standWithin(t.world, cell, p, 1, entityReach); ok {
			t.nav, t.navAt, t.beside = newNavigator(t.world, next, arriveSlack), t.tick, true
			st, err = t.still(a)
			return false, st, err
		}
	}
	st, err = t.drop(a, "no way to it")
	return false, st, err
}

// take selects the slot and reports whether the server has had time to see it.
func (t *Tend) take(a Actuator, slot int, it belief.Item) (bool, error) {
	if !t.held {
		t.held, t.wait = true, herdSelectTicks
		if err := a.SelectHotbar(slot, it); err != nil {
			return false, err
		}
	}
	if t.wait > 0 {
		t.wait--
		return false, nil
	}
	return true, nil
}

func (t *Tend) face(a Actuator, e belief.Entity) (Status, error) {
	yaw, pitch := lookAt(eyeOf(a.Pose().Feet), e.Pos.Add(mgl32.Vec3{0, entityBody / 2, 0}))
	if err := a.Tick(act.Input{Yaw: yaw, Pitch: pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}

func (t *Tend) feed(a Actuator, s belief.Snapshot) (Status, error) {
	e, ok := t.current()
	if !ok || e.InLove || e.Saddled {
		return t.drop(a, "it left or is not to be fed")
	}
	food, ok := t.food(s)
	if !ok {
		t.noFeed, t.phase = true, hdPick
		return t.still(a)
	}
	arrived, st, err := t.reach(a, e)
	if !arrived {
		return st, err
	}
	ready, err := t.take(a, food.Slot, food)
	if err != nil {
		return Failed, err
	}
	if !ready {
		return t.face(a, e)
	}
	if err := a.InteractEntity(e.ID, food.Slot, food); err != nil {
		return Failed, fmt.Errorf("feeding: %w", err)
	}
	t.attempts++
	t.phase, t.wait, t.before = hdConfirm, 0, count(s, food.Name)
	return t.face(a, e)
}

// confirm waits for the server to take the feed: an animal that bred a moment
// ago refuses food, and the unit must not count it.
func (t *Tend) confirm(a Actuator, s belief.Snapshot) (Status, error) {
	e, ok := t.current()
	eaten := false
	if food, have := t.food(s); !have || count(s, food.Name) < t.before {
		eaten = true
	}
	if (ok && e.InLove) || eaten {
		t.fed++
		t.done[t.target] = true
		t.phase = hdPick
		return t.still(a)
	}
	t.wait++
	if t.wait > herdFedTicks || !ok {
		return t.drop(a, "it would not eat")
	}
	return t.face(a, e)
}

func (t *Tend) cull(a Actuator, s belief.Snapshot) (Status, error) {
	e, ok := t.current()
	if !ok {
		listed, died := t.fate()
		switch {
		case t.swings > 0 && died:
			t.killed++
			t.phase, t.wait, t.nav = hdPickup, 0, nil
			return t.still(a)
		case t.swings > 0 && !listed:
			t.lost++
			return t.drop(a, "lost sight of it")
		}
		return t.drop(a, "it left the pen")
	}
	// Judged before every hit: another unit, a player or a wolf may have
	// thinned the pen since the last one.
	if len(t.adults()) <= t.herd.Keep || somebodys(e) || e.InLove {
		return t.drop(a, "no longer spare")
	}
	t.last = e.Pos
	arrived, st, err := t.reach(a, e)
	if !arrived {
		return st, err
	}
	slot, held := weapon(s)
	ready, err := t.take(a, slot, held)
	if err != nil {
		return Failed, err
	}
	if !ready {
		return t.face(a, e)
	}
	if t.swings >= herdSwings {
		return t.drop(a, "it would not die")
	}
	if err := a.Attack(e.ID, slot, held); err != nil {
		return Failed, fmt.Errorf("culling: %w", err)
	}
	t.swings++
	t.wait, t.chased = herdSwingEvery, 0
	return t.face(a, e)
}

// fate says whether the target is still listed at all, and whether it has been
// seen to die.
func (t *Tend) fate() (listed, died bool) {
	t.each(func(e belief.Entity) {
		if e.ID == t.target {
			listed, died = true, e.HealthKnown && e.Health <= 0
		}
	})
	return listed, died
}

// pickup walks to where the animal fell and waits for its drops.
func (t *Tend) pickup(a Actuator) (Status, error) {
	if t.wait == 0 {
		if t.nav == nil {
			t.nav = newNavigator(t.world, cellOf(t.last), farmStand)
			t.chased = 0
		}
		t.chased++
		st, err := t.nav.step(a)
		var te tickError
		switch {
		case errors.As(err, &te):
			return Failed, te.err
		case st == Running && t.chased <= herdChaseTicks:
			return Running, nil
		}
		t.nav, t.wait = nil, 1
		if st == Running {
			return Running, nil
		}
	}
	t.wait++
	if t.wait > herdPickupTicks {
		t.done[t.target] = true
		t.phase = hdPick
	}
	return t.still(a)
}

// HerdStore puts what a cull gained into a chest, leaving what the unit
// already carried. With nothing gained it is done at once.
type HerdStore struct {
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	tend  *Tend
	opts  []Option

	steps *Lazy
}

// NewHerdStore deposits what tend gained into the chest.
func NewHerdStore(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, tend *Tend, opts ...Option) Skill {
	return &HerdStore{world: world, self: self, chest: chest, tend: tend, opts: opts}
}

func (s *HerdStore) Name() string {
	if s.steps != nil {
		return s.steps.Name()
	}
	return "herd_store"
}

// Report is the tending's: a task keeps only its last step's.
func (s *HerdStore) Report() (string, bool) { return s.tend.Report() }

func (s *HerdStore) Ready(sn belief.Snapshot) error { return overworld(sn) }

func (s *HerdStore) gained(sn belief.Snapshot) []Skill {
	var out []Skill
	for _, name := range livestock[s.tend.herd.Animal].yield {
		had, seen := s.tend.start[name]
		if !seen {
			continue
		}
		// What an earlier run could not put away is kept only up to the stock
		// a unit holds of a material. Food is the unit's own, so of that only
		// what was gained goes.
		n := count(sn, name) - had
		if inventory.FoodPoints(name) == 0 {
			n = max(n, count(sn, name)-policyOf(s.opts).KeepBlocks)
		}
		if n > 0 {
			out = append(out, NewDepositChest(s.world, s.self, s.chest, name, n, s.opts...))
		}
	}
	return out
}

func (s *HerdStore) Step(ctx context.Context, a Actuator) (Status, error) {
	if s.steps == nil {
		steps := s.gained(s.self())
		if len(steps) == 0 {
			return Done, nil
		}
		s.steps = NewLazy("herd_store", s.self, func(belief.Snapshot) ([]Skill, error) { return steps, nil })
	}
	return s.steps.Step(ctx, a)
}

func (s *HerdStore) Stop(a Actuator) {
	if s.steps != nil {
		s.steps.Stop(a)
	}
}

func (s *HerdStore) Resume() {
	if s.steps != nil {
		s.steps.Resume()
	}
}

func (s *HerdStore) Seen() (ChestSeen, bool) {
	if s.steps != nil {
		return s.steps.Seen()
	}
	return ChestSeen{}, false
}
