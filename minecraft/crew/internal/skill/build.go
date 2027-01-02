package skill

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

const (
	// maxClears is how often one cell is cleared before it is given up: a
	// block that comes back each time is being put there by something else.
	maxClears = 3
	// retryLevels is how far above a cell the build may be and still go back to
	// it early.
	retryLevels = 3
	// bodyReach is how close, centre to centre, a cell must be to the unit's
	// feet column to count as inside its body. The server refuses a placement
	// under 0.8; the rest covers the last glide of a unit coming to rest.
	bodyReach  = 0.85
	bodyHeight = 1.8
	// stepOffApart keeps a unit that leaves a cell far enough from it that
	// arriving a little short of its spot still clears the cell.
	stepOffApart = 1.8
	// besideReach is how near, along either axis, a cell is to a unit whose
	// body was in it moments ago.
	besideReach = 1.5
)

// BuildCell is one block of a stamp: its absolute cell, the block's name as
// the item table spells it, and the states the blueprint asks for.
type BuildCell struct {
	Pos    protocol.BlockPos
	Block  string
	States map[string]any
}

// BuildSpec is a stamp in the order it must be placed: solid blocks before
// the ones that attach to them.
type BuildSpec struct {
	// Name is the blueprint's, for the log.
	Name   string
	Cells  []BuildCell
	DryRun bool
	// Materials is the chest a unit outside creative mode fetches the
	// stamp's blocks from; nil leaves it needing creative mode.
	Materials *protocol.BlockPos
}

// BuildReport is what a stamp did, or with a dry run would do. It names
// blocks and counts only, never cells.
type BuildReport struct {
	DryRun         bool `json:"dry_run,omitempty"`
	Total          int  `json:"total"`
	Placed         int  `json:"placed"`
	AlreadyCorrect int  `json:"already_correct"`
	Cleared        int  `json:"cleared"`
	// ToPlace is the cells a dry run found still to place.
	ToPlace int `json:"to_place,omitempty"`
	// SkippedState counts, by block name, the cells whose states a click
	// cannot choose: the server derives them from where the unit stands and
	// looks, so placing one would give it the wrong facing.
	SkippedState map[string]int `json:"skipped_state,omitempty"`
	// SkippedItem counts, by block name, the cells whose block has no item
	// of the same name to place.
	SkippedItem map[string]int `json:"skipped_item,omitempty"`
	// Uncontained counts the water cells left dry because the water would have
	// run out of the plan.
	Uncontained int `json:"uncontained,omitempty"`
	// Lacking counts, by the item a unit outside creative mode could get none
	// of, the farm cells left out for want of it.
	Lacking map[string]int `json:"lacking,omitempty"`
	// Unbreakable counts, by block name, what stands in the stamp's cells that
	// a unit outside creative mode cannot break. A stamp that finds any does
	// not start.
	Unbreakable map[string]int `json:"unbreakable,omitempty"`
	// Pillars counts the temporary pillars built to reach high cells.
	Pillars int `json:"pillars,omitempty"`
	// ScaffoldLeft counts scaffold blocks still standing when the stamp ended.
	ScaffoldLeft int `json:"scaffold_left,omitempty"`
}

// BuildReporter is implemented by skills that report a stamp, so the runner
// can pass the report on with the task.
type BuildReporter interface {
	Report() BuildReport
}

// StateWorld is a block store that can read a block's states back.
type StateWorld interface {
	State(protocol.BlockPos) (name string, props map[string]any, known bool)
}

type buildStage int

const (
	bsPlan buildStage = iota
	bsPick
	bsRead
	bsApproach
	bsBreak
	bsStepOff
	bsPlace
	bsSupply
	bsScaffoldSupply
	bsScaffoldWalk
	bsScaffoldClimb
	bsScaffoldLedge
	bsScaffoldBack
	bsTeardown
	bsStart
	bsReturn
	bsWait
	bsPillarPlan
	bsFollow
)

// Build stamps a list of blocks into the world. A cell already holding its
// block is left alone, a wrong block is broken first, and a block is counted
// only once the world shows it, so running a stamp twice builds it once.
type Build struct {
	world path.Blocks
	self  func() belief.Snapshot
	spec  BuildSpec
	log   Logger

	rep   BuildReport
	stage buildStage
	// queue holds the cells still to handle; a cell that cannot be reached
	// yet is deferred to the end once, when later blocks may support it.
	queue    []int
	deferred []int
	tried    map[int]bool
	// A way to a cell can exist for only part of a stamp, so the deferred
	// cells refused for want of one are tried again each time the build rises
	// past level, the height it has reached. early marks such a try, which
	// costs the cell no turn when it is refused.
	unreached map[int]bool
	retry     map[int]bool
	early     bool
	level     int32
	// stranded maps each cell the stamp would have failed on to the progress
	// made by then, plus one. rescue is set from the first of them on.
	stranded map[int]int
	rescue   bool
	// last holds the doors and water, which wait for everything else: a house
	// stays open while there may be scaffolding inside it, or materials still
	// to fetch.
	last []int
	// sown holds the crops, which wait for the water. tended maps each bed and
	// crop counted so far to its count, and relaid counts how often it was lost.
	sown   []int
	tended map[int]*int
	relaid map[int]int
	// A unit outside creative mode lays a bed's soil on one turn and tills it on
	// a later one, once the water is in. soiled marks the beds past their first,
	// noBed says why a bed was left out, and lacks names what could not be had.
	soiled map[int]bool
	// groundwork says the run works ground it was not asked to rebuild: soil is
	// hoed where it stands, and nothing but grass is cleared, whatever turns up
	// in a cell once the run has begun.
	groundwork bool
	noBed      map[protocol.BlockPos]string
	lacks      map[string]bool
	// seekHoe asks for a second hoe, when the one carried has too few uses to
	// clear another bed for, until a trip has been made for it. A build makes
	// one, and hoeTrips bounds the tries at it.
	seekHoe  bool
	hoeTrips int
	// hoesBefore is the hoes carried when the last such trip was set off on.
	hoesBefore int
	// returned says the carried scaffolding has been taken back already, and
	// after is the stage that trip, or one with the empties, leads on to.
	returned bool
	after    buildStage
	// ownEmpties is the empty buckets the unit came with: any past that many
	// was emptied by a build and goes back to the chest. A full one it came
	// with is not among them, being what a build that stopped short leaves
	// behind.
	// handedBack says this visit has tried them, so a chest that cannot take
	// them is not asked again until the next.
	ownEmpties int
	handedBack bool
	// stopped holds from a stop to the resume. The runner stops an interrupted
	// build again when it is cancelled, and what is carried by then may not be
	// what the build left.
	stopped bool
	// waits counts the turns a cell has waited for its support.
	waits map[int]int
	// refused counts the ticks each cell has cost by being refused, stalled
	// those of all of them, and pause what is left of the current wait. putOff
	// marks the cells already sent behind the others for it. atOnce has a
	// refusal end the stamp instead.
	refused map[int]int
	putOff  map[int]bool
	stalled int
	pause   int
	atOnce  bool

	cur    int
	nav    *navigator
	cb     cellBreak
	clears int
	// reread counts the times the cell was read again because its seed had gone,
	// and soughtSeed marks a bed a trip has been made for the seed of.
	reread     int
	soughtSeed bool
	// settling counts the ticks waited for the unit to stop beside the cell,
	// and sliding those spent coming down a ladder before choosing a pillar.
	settling int
	sliding  int
	// closing counts last-gap steps onto a pillar top. A unit held in place
	// never arrives, so after waitTicks the walk is left to the navigator.
	// closingFor is the walk they were counted on.
	closing    int
	closingFor scaffoldWalk
	// standSearches counts the path searches of the last dryStand.
	standSearches int
	// sourced counts the ticks waited for poured water to show as a source.
	sourced int
	// wade says no dry spot serves the cell being poured.
	wade        bool
	approached  bool
	skipAfter   bool
	place       Skill
	verifyState bool
	fetch       Skill
	// recipes holds the cells placed by a table recipe, by cell index.
	recipes map[int]place.Recipe
	follows map[int]follow
	// halves are the cells another cell's placement fills, and leftOut those
	// reported as not placed.
	halves  []int
	leftOut []protocol.BlockPos
	click   clickState

	journal *scaffold.Journal
	// perch is the pillar being used, from choosing it until it is down.
	perch    *perch
	teardown *Teardown
	// stuck holds earlier scaffolding the stamp is building around.
	stuck map[scaffold.Block]bool
	// dead holds the walks known to lead nowhere, search the pillar being
	// looked for, and gave the cells set aside since the last input.
	dead deadWalks
	// relooked counts the fresh walks each cell has had before failing the
	// build, for the stamp as it was at that progress.
	relooked map[[2]int]int
	search   *pillarSearch
	gave     int
	planning planTime
	now      func() time.Time
}

// NewBuild stamps spec's cells.
func NewBuild(world path.Blocks, self func() belief.Snapshot, spec BuildSpec, opts ...Option) *Build {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Build{world: world, self: self, spec: spec, log: o.log, journal: o.scaffold, tried: map[int]bool{}, unreached: map[int]bool{}, retry: map[int]bool{}, now: time.Now, rep: BuildReport{DryRun: spec.DryRun}, level: math.MinInt32}
}

func (b *Build) Name() string { return "build_blueprint" }

func (b *Build) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if !b.spec.DryRun && !s.Creative && b.spec.Materials == nil {
		return errors.New("the unit is not in creative mode and no materials chest was given")
	}
	return nil
}

// Progress is the cells the world shows right, placed now or found so.
func (b *Build) Progress() int { return b.rep.Placed + b.rep.AlreadyCorrect }

func (b *Build) Report() BuildReport { return b.rep }

// LeftOut is the cells the report counts under skipped_state and skipped_item.
// The report names no position, so that it can be logged.
func (b *Build) LeftOut() []protocol.BlockPos { return slices.Clone(b.leftOut) }

// skip reports a cell as not placed.
func (b *Build) skip(c BuildCell, under *map[string]int) {
	bump(under, c.Block)
	b.leftOut = append(b.leftOut, c.Pos)
}

func (b *Build) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return b.fail(a, err)
	}
	if err := overworld(b.self()); err != nil {
		return b.fail(a, err)
	}
	b.watchPerch(a)
	b.dead.movedTo(cellOf(a.Pose().Feet))
	began := b.now()
	b.gave, b.dead.planned = 0, false
	for {
		// Checked before every stage: a block placed or broken earlier in this
		// same step may have opened a way.
		b.noteBuilt()
		var o outcome
		if b.gave >= givesPerTick && b.stage == bsPick {
			o = b.stand(a)
		} else {
			o = b.run(a)
		}
		if !o.again {
			// A death or a lost session drops a build without stopping it.
			b.noteBuckets()
			b.timePlanning(began, b.dead.planned || b.stage == bsPillarPlan)
			if o.st == Failed {
				b.Stop(a)
			}
			return o.st, o.err
		}
	}
}

func (b *Build) run(a Actuator) outcome {
	var o outcome
	switch b.stage {
	case bsPlan:
		o = b.planCells(a)
	case bsPick:
		o = b.pick()
	case bsRead:
		o = b.read(a)
	case bsApproach:
		o = b.approach(a)
	case bsBreak:
		o = b.breakCell(a)
	case bsStepOff:
		o = b.stepOff(a)
	case bsPlace:
		o = b.placeCell(a)
	case bsSupply:
		o = b.supply(a)
	case bsScaffoldSupply:
		o = b.scaffoldSupply(a)
	case bsScaffoldWalk:
		o = b.scaffoldWalk(a)
	case bsScaffoldClimb:
		o = b.scaffoldClimb(a)
	case bsScaffoldLedge:
		o = b.scaffoldStep(a, *b.perch.stand, pillarArrive, bsPick)
	case bsScaffoldBack:
		o = b.scaffoldStep(a, b.perch.top(), topArrive, bsTeardown)
	case bsTeardown:
		o = b.takeDown(a)
	case bsStart:
		o = b.start()
	case bsReturn:
		o = b.giveBack(a)
	case bsWait:
		o = b.waitRefused(a)
	case bsPillarPlan:
		o = b.searchPillar(a)
	case bsFollow:
		o = b.followCell(a)
	}
	return o
}

func (b *Build) fail(a Actuator, err error) (Status, error) {
	b.Stop(a)
	return Failed, err
}

// Stop aborts a break in progress and shuts a materials chest left open.
func (b *Build) Stop(a Actuator) {
	if !b.stopped {
		b.noteBuckets()
	}
	b.stopped = true
	if b.teardown != nil {
		b.teardown.Stop(a)
	}
	switch f := b.fetch.(type) {
	case *Withdraw:
		b.fetch = nil
		f.Stop(a)
	case *Deposit:
		b.fetch = nil
		f.Stop(a)
	}
	if b.cb.open {
		b.cb.open = false
		p := a.Pose()
		_ = a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: b.cb.pos, Phase: act.BreakAbort}})
	}
}

// Resume goes back to reading the cell the unit was on, keeping the counts.
// A pillar the unit may no longer be on is taken down before anything else.
func (b *Build) Resume() {
	b.stopped = false
	// The world may have changed while the unit was away.
	b.dead.forget()
	b.search, b.planning.last = nil, time.Time{}
	// A trip cut short once its hoe had arrived was still made.
	if b.seekHoe && b.hoesCarried() > b.hoesBefore {
		b.seekHoe = false
	}
	// An interrupted early try is still one when the cell is picked again.
	if b.early && b.stage != bsPick && b.stage != bsTeardown {
		b.retry[b.cur] = true
	}
	switch {
	case b.stage == bsPlan, b.stage == bsStart:
	case b.stage == bsReturn:
		b.stage, b.returned, b.handedBack = b.after, false, false
	case b.perch != nil:
		b.abandonPerch()
	default:
		if b.stage != bsPick && b.stage != bsTeardown {
			b.queue = append([]int{b.cur}, b.queue...)
		}
		b.stage = bsPick
	}
	b.nav, b.cb, b.place, b.fetch, b.teardown = nil, cellBreak{}, nil, nil, nil
	if b.stage != bsPlan && b.stage != bsStart && b.scaffoldStanding() {
		b.stage = bsTeardown
	}
}

// planCells sorts every cell into already right, to place, or one the unit
// will not place, before anything is touched.
func (b *Build) planCells(a Actuator) outcome {
	items := a.ItemTable()
	_, canRead := b.world.(StateWorld)
	b.ownEmpties = b.countOwn()
	if !b.spec.DryRun {
		if err := b.adoptScaffolding(); err != nil {
			return outcome{st: Failed, err: err}
		}
	}
	for i, c := range b.spec.Cells {
		b.rep.Total++
		if name, stuck := b.unbreakable(c); stuck {
			bump(&b.rep.Unbreakable, name)
			continue
		}
		switch {
		case b.matches(c):
			b.rep.AlreadyCorrect++
			b.tend(i, &b.rep.AlreadyCorrect)
			// It may be lost while the rest is built, and is then planted.
			if r, ok := clickRecipe(c); ok && blueprint.Crop(c.Block) {
				b.clickWith(i, r)
			}
		case len(c.States) > 0 && !canRead:
			b.skip(c, &b.rep.SkippedState)
		case secondHalf(c):
			b.halves = append(b.halves, i)
		case b.planFollow(a, i, c):
		case blueprint.Unplaceable(c.Block) && !b.pours(c) || items[blueprint.Item(c.Block)] == 0:
			b.skip(c, &b.rep.SkippedItem)
		case b.creativeOnly(c.Block):
			b.skip(c, &b.rep.SkippedState)
		case blueprint.Crop(c.Block) || !blueprint.ClickDerivable(c.States):
			r, ok := clickRecipe(c)
			if _, can := a.(blockClicker); !ok || !can {
				b.skip(c, &b.rep.SkippedState)
				continue
			}
			b.clickWith(i, r)
			b.queue = append(b.queue, i)
		default:
			b.queue = append(b.queue, i)
		}
	}
	b.rep.ToPlace = len(b.queue) + len(b.halves)
	if b.spec.DryRun {
		return b.finish()
	}
	if len(b.rep.Unbreakable) > 0 {
		return outcome{st: Failed, err: cannotBreak(b.rep.Unbreakable)}
	}
	b.rep.ToPlace = 0
	b.stage = bsStart
	return next
}

// start clears the way for the first block: a slot held by scaffolding from
// an earlier job, and any of it still standing.
func (b *Build) start() outcome {
	if err := b.holdable(); err != nil {
		if b.returnScaffolding(bsStart) {
			return next
		}
		return outcome{st: Failed, err: err}
	}
	b.holdLast()
	b.stage = bsPick
	// Blocks left from before would be in the way of the stamp, or of the next
	// pillar.
	if b.scaffoldStanding() {
		if b.journal.GaveUp(b.self().Dimension) {
			b.leaveStanding()
		} else {
			b.stage = bsTeardown
		}
	}
	return next
}

// returnScaffolding takes the scaffold blocks the unit carries back to the
// materials chest, once, and then carries on at then.
func (b *Build) returnScaffolding(then buildStage) bool {
	if !b.survival() || b.journal == nil || b.returned {
		return false
	}
	world, ok := b.world.(ChestWorld)
	if !ok {
		return false
	}
	s := b.self()
	for _, name := range scaffoldBlocks {
		if n := count(s, name); n > 0 && !b.stamps(name) {
			b.returned, b.after = true, then
			b.fetch = NewDepositChest(world, b.self, *b.spec.Materials, name, n, WithLogger(b.log))
			b.stage = bsReturn
			return true
		}
	}
	return false
}

// returnEmpties takes the buckets this build has emptied back to the materials
// chest and then carries on at then. Each keeps a slot of its own, and a unit
// never stores or drops a bucket by itself, so what is kept here is kept for
// good.
func (b *Build) returnEmpties(then buildStage) bool {
	if !b.survival() || b.handedBack {
		return false
	}
	world, ok := b.world.(ChestWorld)
	n := count(b.self(), "bucket") - b.ownEmpties
	if !ok || n <= 0 {
		return false
	}
	b.handedBack, b.after = true, then
	b.fetch = NewDepositChest(world, b.self, *b.spec.Materials, "bucket", n, WithLogger(b.log))
	b.stage = bsReturn
	return true
}

func (b *Build) giveBack(a Actuator) outcome {
	st, err := b.fetch.Step(context.Background(), a)
	if st == Running {
		return outcome{st: Running}
	}
	// Carrying it on costs a slot, not the stamp.
	if st == Failed && b.log != nil {
		b.log.Info("materials_return_failed", map[string]any{"reason": err.Error()})
	}
	b.fetch, b.nav, b.stage = nil, nil, b.after
	return next
}

func (b *Build) stamps(block string) bool {
	for _, c := range b.spec.Cells {
		if c.Block == block {
			return true
		}
	}
	return false
}

// holdLast keeps back what only goes in once the rest stands: a door needs its
// frame, and water runs off until the blocks around it are there. Doors go
// first, so none is left open to the water. Crops wait for both, in sown.
func (b *Build) holdLast() {
	var water []int
	b.queue = slices.DeleteFunc(b.queue, func(i int) bool {
		switch block := b.spec.Cells[i].Block; {
		case strings.HasSuffix(block, "_door"):
			b.last = append(b.last, i)
		case block == "water":
			water = append(water, i)
		case blueprint.Crop(block):
			b.sown = append(b.sown, i)
		default:
			return false
		}
		return true
	})
	b.last = append(b.last, water...)
}

// survival says the blocks must be carried there: the unit has a materials
// chest and no creative inventory.
func (b *Build) survival() bool { return b.spec.Materials != nil && !b.self().Creative }

// holdable refuses, before anything is touched, a stamp with more kinds of
// block than the inventory can take: a survival unit cannot throw a stack
// away to make room, so it would stop partway. The hotbar is no limit, since
// placing swaps a kind up from the backpack, through one empty slot there.
func (b *Build) holdable() error {
	if !b.survival() {
		return nil
	}
	kinds := map[string]bool{}
	for _, i := range b.queue {
		for _, name := range b.needs(b.spec.Cells[i]) {
			kinds[name] = true
		}
	}
	free, hand := inventorySlots, hotbarSlots
	for _, it := range b.self().Inventory {
		name := it.Name
		if inventory.ToolKind(name) == "hoe" {
			name = blueprint.Hoe
		}
		if it.Slot < inventorySlots && !kinds[name] {
			free--
			if it.Slot < hotbarSlots {
				hand--
			}
		}
	}
	need := len(kinds)
	if need > hand {
		need++
	}
	if need > free {
		return fmt.Errorf("the stamp needs %d kinds of block and the inventory has room for %d", len(kinds), free)
	}
	return nil
}

// supply fetches what the cells still to do need beyond what is carried. A
// load bigger than the inventory is taken in trips.
func (b *Build) supply(a Actuator) outcome {
	// Every water cell is a trip of its own, so the last one's bucket goes back
	// now rather than filling the hotbar over a pool.
	if b.fetch == nil && b.returnEmpties(bsSupply) {
		return next
	}
	needs := b.needs(b.cell())
	if b.fetch == nil {
		world, ok := b.world.(ChestWorld)
		if !ok {
			return outcome{st: Failed, err: errors.New("the world cannot open a chest")}
		}
		want := map[string]int{}
		for _, name := range needs {
			want[name]++
		}
		for _, i := range slices.Concat(b.queue, b.deferred, b.last, b.sown) {
			for _, name := range b.needs(b.spec.Cells[i]) {
				want[name]++
			}
		}
		s := b.self()
		opts := []Option{WithLogger(b.log)}
		// One hoe does every bed, and any will do. Water buckets do not stack,
		// so one is carried at a time.
		if want[blueprint.Hoe] > 0 && !b.carries(blueprint.Hoe) || b.seekHoe {
			opts = append(opts, OneOf(1, hoes...))
		}
		delete(want, blueprint.Hoe)
		if bucket := blueprint.Item("water"); want[bucket] > 1 {
			want[bucket] = 1
		}
		for name := range want {
			want[name] -= count(s, name)
		}
		// Scaffolding is fetched with the first load: a unit that has walled
		// itself in by the time it needs a pillar cannot get back to the chest.
		if name, ok := b.scaffoldBlock(a); ok && b.mayClimb() && count(s, name) < scaffoldLoad {
			want[name] = scaffoldLoad - count(s, name)
			opts = append(opts, Anywhere(name))
		}
		b.fetch = NewWithdrawChest(world, b.self, *b.spec.Materials, want, opts...)
	}
	st, err := b.fetch.Step(context.Background(), a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Failed:
		return outcome{st: Failed, err: fmt.Errorf("fetching materials: %w", err)}
	}
	// left is what the chest still holds, so that room is judged by item: one
	// that did not fit says nothing of one the chest never had.
	full, left := false, map[string]int{}
	if w, ok := b.fetch.(*Withdraw); ok {
		seen, _ := w.Seen()
		full, left = w.Full(), seen.Items
	}
	b.fetch, b.handedBack, b.seekHoe = nil, false, false
	// A seed the chest was just seen without is not gone for again.
	at := b.cell().Pos
	if seed := b.seedAt(protocol.BlockPos{at.X(), at.Y() + 1, at.Z()}); b.soughtSeed && !b.carries(seed) && left[seed] == 0 {
		b.lack(seed)
	}
	for _, item := range needs {
		switch {
		case b.carries(item):
		case full && holds(left, item):
			return outcome{st: Failed, err: fmt.Errorf("no room in the inventory for %s", item)}
		// A farm cell is left out; anything else ends the stamp.
		case b.farming(b.cell()):
			b.lack(item)
		default:
			return outcome{st: Failed, err: fmt.Errorf("the materials chest has no %s", item)}
		}
	}
	// The trip left the unit at the chest, so the cell is approached afresh.
	b.nav, b.approached, b.stage = nil, false, bsRead
	return next
}

func bump(m *map[string]int, k string) {
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[k]++
}

// matches says the world already shows the cell's block, with its states
// when it asks for any and the world can read them back.
func (b *Build) matches(c BuildCell) bool {
	// Flowing water goes by the same name as the source a plan asks for.
	source := c.Block == "water" && len(c.States) == 0
	sw, ok := b.world.(StateWorld)
	if len(c.States) == 0 && !(source && ok) {
		n, known := b.world.Block(c.Pos)
		return known && (n == c.Block || grassed(c.Block, n) || b.fruited(c, n))
	}
	if !ok {
		return false
	}
	n, props, known := sw.State(c.Pos)
	if !known || n != c.Block || props == nil {
		return false
	}
	if source {
		depth, has := stateInt(props["liquid_depth"])
		return has && depth == 0
	}
	for k, want := range c.States {
		if !sameState(props[k], want) {
			return false
		}
	}
	return true
}

// grassed says found is what dirt laid as the plan asks has since grown into,
// which is nothing to undo.
func grassed(want, found string) bool { return want == "dirt" && found == "grass_block" }

// sameState compares a state read off the wire with one from a blueprint,
// whose integers and flags may not share a Go type.
func sameState(got, want any) bool {
	g, gi := stateInt(got)
	w, wi := stateInt(want)
	if gi && wi {
		return g == w
	}
	return got == want
}

func stateInt(v any) (int64, bool) {
	switch n := v.(type) {
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case float64:
		return int64(n), n == math.Trunc(n)
	}
	return 0, false
}

// unbreakableBlocks cannot be broken by hand or tool outside creative mode.
var unbreakableBlocks = map[string]bool{
	"bedrock": true, "barrier": true, "border_block": true, "allow": true, "deny": true,
	"structure_void": true, "structure_block": true, "jigsaw": true,
	"command_block": true, "chain_command_block": true, "repeating_command_block": true,
	"end_portal": true, "end_portal_frame": true, "end_gateway": true, "reinforced_deepslate": true,
}

// unbreakable names what stands in a cell and can never be cleared from it.
func (b *Build) unbreakable(c BuildCell) (string, bool) {
	name, known := b.world.Block(c.Pos)
	if !known || b.self().Creative || b.matches(c) {
		return "", false
	}
	// A light block's level is part of its name.
	return name, unbreakableBlocks[name] || strings.HasPrefix(name, "light_block")
}

func cannotBreak(found map[string]int) error {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(found)) {
		parts = append(parts, fmt.Sprintf("%s (%d)", name, found[name]))
	}
	return fmt.Errorf("the footprint holds blocks that cannot be broken: %s", strings.Join(parts, ", "))
}

func (b *Build) finish() outcome {
	if b.journal != nil && !b.spec.DryRun {
		b.rep.ScaffoldLeft = len(b.journal.Standing(b.self().Dimension))
	}
	if b.log != nil {
		b.log.Info("blueprint_stamped", map[string]any{
			"total": b.rep.Total, "placed": b.rep.Placed, "already_correct": b.rep.AlreadyCorrect,
			"cleared": b.rep.Cleared, "skipped_state": sum(b.rep.SkippedState), "skipped_item": sum(b.rep.SkippedItem),
			"unbreakable": sum(b.rep.Unbreakable),
			"uncontained": b.rep.Uncontained,
			"lacking":     b.rep.Lacking,
			"dry_run":     b.rep.DryRun,
		})
	}
	return outcome{st: Done}
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func (b *Build) pick() outcome {
	if len(b.queue) == 0 && b.perched() {
		b.stage = bsTeardown
		if b.perch.stand != nil {
			b.nav, b.stage = nil, bsScaffoldBack
		}
		return next
	}
	if len(b.queue) == 0 {
		b.queue, b.deferred = b.deferred, nil
	}
	if len(b.queue) == 0 && len(b.last) > 0 {
		// Once the doors are in, the chest may be out of reach.
		if b.returnScaffolding(bsPick) {
			return next
		}
		b.queue, b.last = b.last, nil
	}
	if len(b.queue) == 0 {
		// Beds and crops are looked at whenever the queue runs out: before the
		// crops, when the water is in and a bed laid again stays, and at the end.
		b.queue, b.sown = b.bedByBed(append(b.lost(), b.sown...)), nil
	}
	if len(b.queue) == 0 {
		if b.returnEmpties(bsPick) {
			return next
		}
		b.judgeHalves()
		return b.finish()
	}
	b.retryUnreached()
	b.cur, b.queue = b.queue[0], b.queue[1:]
	b.early = b.retry[b.cur]
	delete(b.retry, b.cur)
	b.nav, b.cb, b.place = nil, cellBreak{}, nil
	b.clears, b.settling, b.sliding, b.sourced, b.approached, b.skipAfter, b.verifyState = 0, 0, 0, 0, false, false, false
	b.reread, b.soughtSeed = 0, false
	b.wade = false
	b.click = clickState{}
	b.stage = bsRead
	return next
}

// retryUnreached puts the cells that had no way to them ahead of the next one,
// when that one is higher than anything handled so far. Only cells just below
// it are worth the search.
func (b *Build) retryUnreached() {
	y := b.spec.Cells[b.queue[0]].Pos.Y()
	if b.perched() || y <= b.level {
		return
	}
	b.level = y
	var again, rest []int
	for _, i := range b.deferred {
		if below := y - b.spec.Cells[i].Pos.Y(); b.unreached[i] && below > 0 && below <= retryLevels {
			again = append(again, i)
			b.retry[i] = true
			continue
		}
		rest = append(rest, i)
	}
	b.queue, b.deferred = append(again, b.queue...), rest
}

// putBack returns a cell to the deferred ones where it was: they are kept in
// the order they must be placed, one supporting another, with the doors and
// then the water behind the rest.
func (b *Build) putBack() {
	rank := func(i int) int {
		switch block := b.spec.Cells[i].Block; {
		case block == "water":
			return 2
		case strings.HasSuffix(block, "_door"):
			return 1
		}
		return 0
	}
	b.deferred = append(b.deferred, b.cur)
	slices.SortFunc(b.deferred, func(i, j int) int { return cmp.Or(rank(i)-rank(j), i-j) })
}

func (b *Build) cell() BuildCell { return b.spec.Cells[b.cur] }

// giveUp puts a cell that cannot be done now at the end of the queue, once,
// then fails the stamp on its second refusal. A cell the server refuses is
// given longer.
func (b *Build) giveUp(a Actuator, err error) outcome {
	b.gave++
	if errors.Is(err, errUnconfirmed) || errors.Is(err, errNotPlaced) {
		return b.refusedCell(a, err)
	}
	// Nothing fails from on top of a pillar: the cell waits until the unit is
	// down again.
	if b.perched() {
		b.perch.held = append(b.perch.held, b.cur)
		b.stage = bsPick
		return next
	}
	if b.early {
		b.putBack()
		b.stage = bsPick
		return next
	}
	// The block it leans on may be one the server has yet to take. The waits
	// are bounded, as two refused cells can lean on each other.
	if errors.Is(err, act.ErrNoSupport) && b.waits[b.cur] < maxWaits && b.leansOnRefused() {
		b.wait()
		b.deferred = append(b.deferred, b.cur)
		b.stage = bsPick
		return next
	}
	// A turn lost for want of a way there was no wait for a support.
	if b.unreached[b.cur] && errors.Is(err, act.ErrNoSupport) {
		b.unreached[b.cur] = false
		b.deferred = append(b.deferred, b.cur)
		b.stage = bsPick
		return next
	}
	if b.tried[b.cur] {
		if errors.Is(err, errReach) {
			// A pillar is chosen by what can be walked to, and from part way up
			// a ladder nothing can.
			pose := a.Pose()
			if col, ok := (&navigator{world: b.world}).ladderNear(pose); ok && !pose.OnGround && b.sliding < holdTicks {
				b.sliding++
				b.nav, b.place = nil, nil
				if err := a.Tick(slide(pose, col)); err != nil {
					return outcome{st: Failed, err: tickError{err}}
				}
				return outcome{st: Running}
			}
			if b.planPerch(a, err) {
				return next
			}
		}
		return b.abandonCell(err)
	}
	b.tried[b.cur] = true
	b.unreached[b.cur] = errors.Is(err, errReach)
	b.deferred = append(b.deferred, b.cur)
	b.stage = bsPick
	return next
}

// lookAgain puts the current cell back to be tried with every walk searched,
// when memory had a say in failing the build on it: someone else may have
// opened a way, which the build cannot see. A way that opens during a search is
// missed by it, so the cell gets a second fresh try, which makes as many
// searches as it would have had with nothing remembered.
func (b *Build) lookAgain() bool {
	key := [2]int{b.cur, b.built()}
	n := b.relooked[key]
	if n == freshLooks || n == 0 && !b.dead.recalled {
		return false
	}
	if b.relooked == nil {
		b.relooked = map[[2]int]int{}
	}
	b.relooked[key] = n + 1
	b.dead.forget()
	b.queue = append([]int{b.cur}, b.queue...)
	b.stage = bsPick
	return true
}

// abandonCell is what is left for a cell no walk and no pillar serves.
func (b *Build) abandonCell(err error) outcome {
	if errors.Is(err, errReach) {
		if b.outlast() {
			return next
		}
		if b.lookAgain() {
			return next
		}
	}
	return outcome{st: Failed, err: fmt.Errorf("placing %s: %w", b.cell().Block, err)}
}

func (b *Build) read(a Actuator) outcome {
	c := b.cell()
	name, known := b.world.Block(c.Pos)
	if known && b.groundwork && b.occupied(c, name) {
		b.stage = bsPick
		return next
	}
	// A cell out of sight when the stamp was planned is judged here.
	if stuck, is := b.unbreakable(c); is {
		return outcome{st: Failed, err: cannotBreak(map[string]int{stuck: 1})}
	}
	// Judged before anything is broken: what a farm's cell takes is in hand, or
	// the cell is left as it is.
	if known && b.farming(c) && !b.matches(c) && !(b.pours(c) && !b.contained(c.Pos)) {
		if o, done := b.equip(c); done {
			return o
		}
	}
	switch {
	case known && b.matches(c):
		// A refused cell's block can still turn up, and the unit placed it.
		count := &b.rep.AlreadyCorrect
		if b.refused[b.cur] > 0 {
			count = &b.rep.Placed
		}
		*count++
		b.tend(b.cur, count)
		b.stage = bsPick
	// Judged before anything is broken: a cell that is to stay dry is left as
	// it is.
	case known && b.pours(c) && !b.contained(c.Pos):
		b.rep.Uncontained++
		b.stage = bsPick
	case known && b.hoed(c) && b.soil(c.Pos):
		return b.workSoil(c)
	case known && (name == "air" || name == "water" || name == "flowing_water"):
		if b.judgeWater(c) {
			return next
		}
		if at, above, is := b.covered(c); is {
			if !b.approached {
				b.stage = bsApproach
				return next
			}
			b.cb, b.stage = cellBreak{pos: at, name: above}, bsBreak
			return next
		}
		if b.survival() && !b.farming(c) && count(b.self(), blueprint.Item(c.Block)) == 0 {
			// Fetching from a pillar would mean walking off it.
			if b.perched() {
				b.perch.held = append(b.perch.held, b.cur)
				b.stage = bsPick
				return next
			}
			b.stage = bsSupply
		} else {
			b.stage = bsStepOff
		}
	case known && b.tills(c) && b.hoeSpent():
		return b.replaceHoe(c)
	case !b.approached:
		b.stage = bsApproach
	case !known:
		return outcome{st: Failed, err: fmt.Errorf("a cell for %s is in an unloaded chunk", c.Block)}
	default:
		b.cb = cellBreak{pos: c.Pos, name: name}
		b.stage = bsBreak
	}
	return next
}

// approach brings the eye within reach of the cell, so what is in it can be
// read for certain and cleared.
func (b *Build) approach(a Actuator) outcome {
	c := b.cell()
	pose := a.Pose()
	reach := float32(placeReach - arriveSlack)
	// A pillar was chosen for the cells perchReach from its middle. Where the
	// unit came to rest on it uses up the rest of the reach, and it cannot
	// step closer.
	if b.perched() {
		reach = placeReach
	}
	if centre(c.Pos).Sub(eyeOf(pose.Feet)).Len() <= reach {
		b.approached, b.nav, b.stage = true, nil, bsRead
		return next
	}
	// A walk from a pillar could climb onto the structure, from where the
	// pillar cannot be taken down underfoot.
	if b.perched() {
		return b.giveUp(a, errReach)
	}
	if b.nav == nil {
		stand, ok := standNear(b.world, c.Pos, pose, 0)
		if !ok {
			return b.giveUp(a, fmt.Errorf("%w: no standing spot within reach", errReach))
		}
		b.nav = newNavigator(b.world, stand, arriveSlack)
		b.nav.dead = &b.dead
	}
	st, err := b.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		b.approached, b.nav, b.stage = true, nil, bsRead
		return next
	}
	return b.giveUp(a, fmt.Errorf("%w: getting to the cell: %w", errReach, err))
}

func (b *Build) breakCell(a Actuator) outcome {
	done, err := driveBreak(b.world, &b.cb, a, a.Pose())
	if err != nil {
		return outcome{st: Failed, err: err}
	}
	if !done {
		return outcome{st: Running}
	}
	b.rep.Cleared++
	if b.skipAfter {
		b.skip(b.cell(), &b.rep.SkippedState)
		b.stage = bsPick
		return next
	}
	if b.clears++; b.clears > maxClears {
		return outcome{st: Failed, err: fmt.Errorf("a cell for %s keeps refilling", b.cell().Block)}
	}
	b.stage = bsRead
	return next
}

// stepOff moves the unit out of the cell it is about to fill: the server
// refuses a block placed into the placer's own body.
func (b *Build) stepOff(a Actuator) outcome {
	c := b.cell()
	pose := a.Pose()
	// A walk off is not dropped in mid-jump.
	if b.nav == nil || pose.OnGround {
		// Judged only once the unit has stopped: a moving one can glide back
		// into the cell, and the server's view of it trails the unit's own.
		// The walk off ends as soon as the unit is clear, so that it stops too.
		if (b.nav == nil || !b.inTheWay(c, pose.Feet)) && stillBeside(pose, c.Pos) && b.settling < waitTicks {
			b.nav = nil
			b.settling++
			return b.stand(a)
		}
		if !b.inTheWay(c, pose.Feet) {
			b.nav, b.stage = nil, bsPlace
			return next
		}
	}
	if b.perched() {
		return b.giveUp(a, errReach)
	}
	if b.nav == nil {
		var stand protocol.BlockPos
		var ok bool
		if b.rescue {
			stand, ok = b.walkable(c, pose)
		}
		if !ok {
			if b.pours(c) && !b.wade {
				if stand, ok = b.dryStand(c, pose); !ok {
					b.wade = true
					return next
				}
			} else if stand, ok = standNear(b.world, c.Pos, pose, stepOffApart); !ok {
				return b.giveUp(a, fmt.Errorf("%w: no standing spot beside the cell", errReach))
			}
		}
		b.nav = newNavigator(b.world, stand, arriveSlack)
		b.nav.dead = &b.dead
	}
	st, err := b.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		b.nav, b.stage = nil, bsPlace
		return next
	}
	return b.giveUp(a, fmt.Errorf("%w: stepping off the cell: %w", errReach, err))
}

// stillBeside says a unit next to a cell is still moving.
func stillBeside(pose act.Pose, at protocol.BlockPos) bool {
	return pose.Carry.Len() > settledSpeed &&
		math.Abs(float64(pose.Feet.X())-float64(at.X())-0.5) < besideReach &&
		math.Abs(float64(pose.Feet.Z())-float64(at.Z())-0.5) < besideReach
}

func bodyIn(feet mgl32.Vec3, at protocol.BlockPos) bool {
	return math.Abs(float64(feet.X())-float64(at.X())-0.5) < bodyReach &&
		math.Abs(float64(feet.Z())-float64(at.Z())-0.5) < bodyReach &&
		float64(feet.Y()) < float64(at.Y())+1 && float64(feet.Y())+bodyHeight > float64(at.Y())
}

func (b *Build) placeCell(a Actuator) outcome {
	c := b.cell()
	if f, ok := b.follows[b.cur]; ok {
		c = f.base
	}
	if r, ok := b.recipes[b.cur]; ok {
		return b.clickCell(a, c, r)
	}
	// A placement under way is its soil going in, which shows before it is done.
	if b.place == nil && b.hoed(c) && (b.soil(c.Pos) || b.matches(c)) {
		return b.tillBed(a, c)
	}
	if b.place == nil {
		item, block := b.lays(c)
		b.place = newPlaceAs(b.world, b.self, c.Pos, item, block, WithLogger(b.log))
		b.place.(*Place).late, b.place.(*Place).grows = b.refused[b.cur] > 0, true
		b.place.(*Place).ap.dead = &b.dead
		if b.perched() {
			b.place.(*Place).ap.reach, b.place.(*Place).ap.stay = placeReach, true
		}
	}
	st, err := b.place.Step(context.Background(), a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Failed:
		if errors.Is(err, act.ErrNoSupport) {
			// Later cells may give it a plain neighbour, so the sneaking
			// click is for a cell that has already waited its turn.
			if r, ok := b.againstInteractive(a, c.Pos); ok && b.tried[b.cur] && !b.early {
				b.clickWith(b.cur, r)
				b.place = nil
				return next
			}
			return b.giveUp(a, err)
		}
		if errors.Is(err, errReach) || errors.Is(err, act.ErrOutOfReach) {
			b.place = nil
			if !errors.Is(err, errReach) {
				err = fmt.Errorf("%w: %w", errReach, err)
			}
			return b.giveUp(a, err)
		}
		if errors.Is(err, errUnconfirmed) && !b.atOnce && b.unfilled(c.Pos) {
			return b.giveUp(a, err)
		}
		return outcome{st: Failed, err: fmt.Errorf("placing %s: %w", c.Block, err)}
	}
	if b.pours(c) {
		return b.confirmSource(a, c)
	}
	return b.verify(c)
}

// verify counts a block now standing in its cell. The name matched; the states
// the click was meant to give are read back too, and a block that came out
// otherwise is taken away again rather than left standing wrong.
func (b *Build) verify(c BuildCell) outcome {
	if f, ok := b.follows[b.cur]; ok {
		c = b.cell()
		// What was just laid is the cell's first form: the rest is clicked on.
		if _, on := f.left(b.world.(StateWorld), c); on && !b.matches(c) && b.stage == bsPlace {
			b.click, b.stage = clickState{}, bsFollow
			return next
		}
	}
	if len(c.States) > 0 && !b.matches(c) {
		return b.discard(c)
	}
	// Only the soil is in: the bed is counted once it is tilled, with a hoe,
	// whatever click laid the soil.
	if b.tills(c) && !b.matches(c) {
		delete(b.recipes, b.cur)
		b.approached, b.place = false, nil
		b.dead.forget()
		return b.workSoil(c)
	}
	b.rep.Placed++
	b.tend(b.cur, &b.rep.Placed)
	b.stage = bsPick
	return next
}

// discard breaks a block that did not come out as planned and reports it.
func (b *Build) discard(c BuildCell) outcome {
	name, known := b.world.Block(c.Pos)
	if !known {
		name = c.Block
	}
	// With nothing there to break, the cell is only reported.
	if repair.IsAir(name) {
		b.skip(c, &b.rep.SkippedState)
		b.stage = bsPick
		return next
	}
	b.skipAfter, b.approached = true, true
	b.cb = cellBreak{pos: c.Pos, name: name}
	b.stage = bsBreak
	return next
}

// BlueprintCells places a blueprint's blocks in the world: rotated, with min
// the corner of the footprint, in the order they must be placed. A state the
// game sets by itself is left out, so the block is neither chosen nor judged by
// it.
func BlueprintCells(bp *blueprint.Blueprint, min protocol.BlockPos, rotation int) []BuildCell {
	cells := bp.Cells(rotation)
	out := make([]BuildCell, len(cells))
	for i, c := range cells {
		out[i] = BuildCell{
			Pos:    protocol.BlockPos{min.X() + int32(c.Pos.X), min.Y() + int32(c.Pos.Y), min.Z() + int32(c.Pos.Z)},
			Block:  c.Block.Name,
			States: blueprint.Chosen(c.Block.Name, c.Block.States),
		}
	}
	return out
}
