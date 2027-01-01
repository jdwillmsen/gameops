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

// cropSeeds is every crop the unit farms and what plants it again.
var cropSeeds = map[string]string{
	"wheat": "wheat_seeds", "carrots": "carrot", "potatoes": "potato", "beetroot": "beetroot_seeds",
}

const (
	// ripeGrowth is the growth state at which all four crops are fully grown.
	ripeGrowth = 7
	// farmStand is how close to a crop's middle the unit stands to work it,
	// near enough that what drops is picked up.
	farmStand = 0.6
	// farmPickupTicks covers a drop's pickup delay.
	farmPickupTicks = 30
	// farmApart is how far off a cell's column the unit stands to sow it: the
	// server does not take a seed placed into the unit's own cell.
	farmApart = 1.5
	// farmSeedReserve of each seed stays with the unit: a harvest of wheat or
	// beetroot can give none back.
	farmSeedReserve = inventory.SeedReserve
	// farmStands bounds how many spots beside a raised field one crop is tried
	// from, not counting those there is no way to.
	farmStands = 6
	// farmNamed is how many crops left ripe a report names.
	farmNamed = 6
)

var errFarmNoTrample = errors.New("cannot reach crop without trampling farmland")

type farmPhase int

const (
	fmNext farmPhase = iota
	fmWalk
	fmBreak
	fmPickup
	fmPlant
	fmFetch
	fmTill
)

// Farm harvests the fully grown crops inside a plot and sows each cell again
// from what the unit carries. It breaks nothing outside the plot, nothing
// still growing and nothing that does not stand on farmland.
//
// Farmland turns to dirt under a unit that lands on it, so the unit never
// jumps beside farmland and refuses a plot it could drop into from a ledge.
type Farm struct {
	world path.Blocks
	self  func() belief.Snapshot
	plot  Area
	log   Logger
	opts  []Option

	cells  []protocol.BlockPos
	built  bool
	idx    int
	phase  farmPhase
	nav    *navigator
	cell   protocol.BlockPos
	crop   string
	waited int
	// clicks counts the hoe clicks on the bed in hand.
	clicks  int
	sow     Skill
	harvest int
	planted int
	// owed says the cell in hand has been cut and not yet sown, and aside
	// that the unit has already stepped off it.
	owed  bool
	aside bool
	// cutting says the cell in hand has a break started and not yet counted,
	// and open that the server still holds that break.
	cutting bool
	open    bool
	// raised says a walk onto the field ended below it, which has the unit
	// work from the ground beside it. stand is the spot being walked to, and
	// edge that it is one of those rather than the cell itself. shut holds the
	// spots there is no way to, and tried those the cell in hand has ruled out.
	// away says the unit has been to the chest and not walked back yet, which may
	// take it over a fence round the field.
	raised bool
	away   bool
	edge   bool
	stand  protocol.BlockPos
	shut   map[protocol.BlockPos]bool
	tried  map[protocol.BlockPos]bool
	// missed holds why each ripe crop the unit gave up on was left.
	missed map[protocol.BlockPos]error
	// sowing is the second pass, over farmland standing empty.
	sowing bool
	left   int
	// sowAs is the crop the task names for empty cells, and was what each
	// cell this run broke had been growing.
	sowAs string
	was   map[protocol.BlockPos]string
	// unsown holds every cell harvested and not confirmed as sown again. The
	// world cannot say this later: its soil may be dirt by then, or unread.
	unsown map[protocol.BlockPos]bool
	// beds holds the cells seen over farmland, which may be dirt by the time
	// they are sown.
	beds map[protocol.BlockPos]bool
	// short holds the beds the sowing pass passed over for want of seed.
	short map[protocol.BlockPos]bool
	// unreached and untilled hold the beds the unit could not get to, or could
	// not make farmland again.
	unreached map[protocol.BlockPos]bool
	untilled  map[protocol.BlockPos]bool
	seeds     *seedFetch
	// why is what the report says of the bare cells.
	why     string
	lastErr error
}

// IsCrop says whether a farm can grow the block of that name.
func IsCrop(name string) bool {
	_, ok := cropSeeds[name]
	return ok
}

// NewFarm farms the crops in the plot, whose y range holds the crop cells.
// Cells already empty are sown with sowAs, and left alone when it is "".
func NewFarm(world path.Blocks, self func() belief.Snapshot, plot Area, sowAs string, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Farm{world: world, self: self, plot: plot, sowAs: sowAs, was: map[protocol.BlockPos]string{}, unsown: map[protocol.BlockPos]bool{},
		beds: map[protocol.BlockPos]bool{}, short: map[protocol.BlockPos]bool{}, seeds: o.seeds,
		unreached: map[protocol.BlockPos]bool{}, untilled: map[protocol.BlockPos]bool{},
		shut: map[protocol.BlockPos]bool{}, tried: map[protocol.BlockPos]bool{}, missed: map[protocol.BlockPos]error{}, log: o.log, opts: opts}
}

func (f *Farm) Name() string { return "farm" }

// Progress counts crops harvested.
func (f *Farm) Progress() int { return f.harvest }

// Report says what the run did.
func (f *Farm) Report() (string, bool) {
	if f.harvest == 0 && f.planted == 0 && f.left == 0 && len(f.missed) == 0 {
		return "nothing was ripe", true
	}
	msg := fmt.Sprintf("harvested %d, replanted %d", f.harvest, f.planted)
	if f.left > 0 {
		msg += fmt.Sprintf(", left %d bare", f.left)
		if f.why != "" {
			msg += " (" + f.why + ")"
		}
	}
	if len(f.missed) > 0 {
		msg += "; " + f.missedCells()
	}
	return msg, true
}

// missedCells says how many ripe crops were left standing, why, and where the
// first few are. The count leads, as a long result is cut short on its way to
// the controller.
func (f *Farm) missedCells() string {
	var where, why []string
	for _, c := range f.cells {
		err := f.missed[c]
		if err == nil {
			continue
		}
		where = append(where, fmt.Sprintf("%d,%d,%d", c.X(), c.Y(), c.Z()))
		if !slices.Contains(why, err.Error()) {
			why = append(why, err.Error())
		}
	}
	msg := fmt.Sprintf("left %d ripe (%s) at %s", len(where), strings.Join(why, "; "), strings.Join(where[:min(len(where), farmNamed)], ", "))
	if len(where) > farmNamed {
		msg += fmt.Sprintf(" and %d more", len(where)-farmNamed)
	}
	return msg
}

func (f *Farm) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if _, ok := f.world.(path.States); !ok {
		return errors.New("this unit cannot read how grown a crop is")
	}
	return f.level()
}

// level refuses a plot with something to stand on a block above its farmland
// right beside it: a planned walk could step off it onto the soil.
func (f *Farm) level() error {
	for _, c := range f.plotCells() {
		if !f.farmland(below(c)) {
			continue
		}
		for dx := int32(-1); dx <= 1; dx++ {
			for dz := int32(-1); dz <= 1; dz++ {
				n := protocol.BlockPos{c.X() + dx, c.Y() + 1, c.Z() + dz}
				if path.Standable(f.world, n) && !path.Standable(f.world, below(n)) {
					return errors.New("the plot has a raised edge a unit could drop from; level it")
				}
			}
		}
	}
	return nil
}

func below(p protocol.BlockPos) protocol.BlockPos {
	return protocol.BlockPos{p.X(), p.Y() - 1, p.Z()}
}

func (f *Farm) farmland(p protocol.BlockPos) bool {
	name, known := f.world.Block(p)
	return known && name == "farmland"
}

// plotCells lists the box row by row, every other row reversed, so the walk
// between cells stays short.
func (f *Farm) plotCells() []protocol.BlockPos {
	var out []protocol.BlockPos
	row := 0
	for y := f.plot.Min.Y(); y <= f.plot.Max.Y(); y++ {
		for z := f.plot.Min.Z(); z <= f.plot.Max.Z(); z++ {
			for i := int32(0); i <= f.plot.Max.X()-f.plot.Min.X(); i++ {
				x := f.plot.Min.X() + i
				if row%2 == 1 {
					x = f.plot.Max.X() - i
				}
				out = append(out, protocol.BlockPos{x, y, z})
			}
			row++
		}
	}
	return out
}

// ripe is the crop standing fully grown on farmland in the cell, if one is.
// A growth the unit cannot read is not ripe.
func (f *Farm) ripe(c protocol.BlockPos) (string, bool) {
	states, ok := f.world.(path.States)
	if !ok || !f.farmland(below(c)) {
		return "", false
	}
	name, props, known := states.State(c)
	if _, crop := cropSeeds[name]; !known || !crop {
		return "", false
	}
	var growth int
	switch v := props["growth"].(type) {
	case int32:
		growth = int(v)
	case int:
		growth = v
	case uint8:
		growth = int(v)
	}
	return name, growth >= ripeGrowth
}

// Stop ends a break the server still holds, which would otherwise go on to
// destroy the block and anything put back there.
func (f *Farm) Stop(a Actuator) {
	if f.open {
		_ = f.abort(a)
	}
	if f.seeds != nil {
		if s, ok := f.seeds.visit.(Stopper); ok {
			s.Stop(a)
		}
	}
}

func (f *Farm) abort(a Actuator) error {
	f.open = false
	p := a.Pose()
	return a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch, Break: &act.BreakAction{Pos: f.cell, Phase: act.BreakAbort}})
}

// Resume walks back to the cell in hand. One already harvested is still owed
// its seed.
func (f *Farm) Resume() {
	f.nav, f.sow, f.waited, f.aside = nil, nil, 0, false
	clear(f.shut)
	clear(f.tried)
	switch f.phase {
	case fmNext:
	case fmFetch:
		f.restartFetch()
	default:
		f.phase = fmWalk
	}
}

func (f *Farm) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	snap := f.self()
	if err := overworld(snap); err != nil {
		return Failed, err
	}
	if !f.built {
		f.built, f.cells = true, f.plotCells()
		for _, c := range f.cells {
			if f.farmland(below(c)) {
				f.beds[c] = true
			}
		}
	}
	soft := softStep{Actuator: a, world: f.world}
	for {
		var o outcome
		switch f.phase {
		case fmNext:
			o = f.pick()
		case fmWalk:
			o = f.walk(soft)
		case fmBreak:
			o = f.cut(soft)
		case fmPickup:
			o = f.pickup(soft)
		case fmPlant:
			o = f.plant(ctx, soft, snap)
		case fmFetch:
			o = f.fetch(ctx, soft)
		case fmTill:
			// The soft step hides the clicking of a chosen face.
			o = f.till(a)
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

// pick moves on to the next ripe crop, and once those are done to the next
// empty farmland, which an interrupted or seedless run leaves behind.
func (f *Farm) pick() outcome {
	for {
		for f.idx < len(f.cells) {
			c := f.cells[f.idx]
			f.idx++
			var crop string
			var ok bool
			if f.sowing {
				crop, ok = f.sowable(c)
			} else {
				crop, ok = f.ripe(c)
			}
			if ok {
				f.cell, f.crop, f.phase, f.nav, f.aside = c, crop, fmWalk, nil, false
				f.owed, f.cutting = f.sowing, false
				clear(f.tried)
				return next
			}
		}
		if f.sowing {
			if f.shortNowCarried() {
				f.idx = 0
				continue
			}
			// Asked once the carried seed is in the ground, which may be what
			// makes room for more.
			if f.startFetch() {
				f.idx = 0
				return next
			}
			break
		}
		f.sowing, f.idx = true, 0
	}
	for _, c := range f.cells {
		if f.unsown[c] || f.bare(c) || f.turned(c) {
			f.left++
		}
		if _, ripe := f.ripe(c); !ripe {
			delete(f.missed, c)
		}
	}
	f.why = f.bareWhy()
	// A run that cut something is done, and names what it left: failing would
	// keep the harvest out of the chest.
	if f.harvest == 0 && f.planted == 0 && f.lastErr != nil {
		return outcome{st: Failed, err: fmt.Errorf("farming: %w", f.lastErr)}
	}
	if f.log != nil {
		f.log.Info("farm_done", map[string]any{"harvested": f.harvest, "replanted": f.planted, "bare": f.left, "left_ripe": len(f.missed)})
	}
	return outcome{st: Done}
}

func (f *Farm) bare(c protocol.BlockPos) bool {
	name, known := f.world.Block(c)
	return known && name == "air" && f.farmland(below(c))
}

// shortNowCarried says a bed passed over for want of seed can be sown after
// all, with what was picked up on the way round the others.
func (f *Farm) shortNowCarried() bool {
	again := false
	for c := range f.short {
		if count(f.self(), cropSeeds[f.cropAt(c)]) > 0 {
			delete(f.short, c)
			again = true
		}
	}
	return again
}

// sowable is the crop to sow in an empty cell, if it is known and the unit
// carries its seed. What the cell grew is known when this run cut it, or else
// when the task named it. It is never read from the neighbours, which in a
// field of several crops may be another strip.
func (f *Farm) sowable(c protocol.BlockPos) (string, bool) {
	turned := f.turned(c)
	if !f.bare(c) && !turned {
		return "", false
	}
	crop := f.cropAt(c)
	why := ""
	switch snap := f.self(); {
	case crop == "":
		why = "its crop is unknown; name one in the task"
	case !snap.Creative && count(snap, cropSeeds[crop]) < 1:
		why, f.short[c] = "no seed for it", true
	case turned && !f.canTill():
		why = "turned to dirt and no hoe"
	}
	if why != "" {
		f.crop = crop
		f.leftBare(why)
		return "", false
	}
	return crop, true
}

func (f *Farm) walk(a Actuator) outcome {
	if f.nav == nil {
		// Farmland stops short of a full block, so feet on it are in its own
		// cell, not the crop's.
		f.stand, f.edge = below(f.cell), false
		// Dirt is a full block, so feet on it are in the crop's cell.
		if f.turned(f.cell) {
			f.stand = f.cell
		}
		if f.raised {
			if c, ok := f.standBeside(); ok {
				f.stand, f.edge = c, true
			}
		}
		f.nav = newNavigator(f.ground(), f.stand, farmStand)
	}
	st, err := f.nav.step(a)
	var te tickError
	switch {
	case errors.As(err, &te):
		return outcome{st: Failed, err: te.err}
	case st == Running:
		return outcome{st: Running}
	}
	f.nav = nil
	if st == Failed {
		return f.walkFailed(a, err)
	}
	f.away = false
	switch _, ripe := f.ripe(f.cell); {
	case ripe, f.cutting:
		f.phase, f.waited = fmBreak, 0
	case f.owed:
		f.phase = fmPlant
	default:
		f.phase = fmNext
	}
	return next
}

// walkFailed tries the cell in hand from somewhere else, and gives up on it
// when nowhere is left. One cell out of reach must not end the harvest.
func (f *Farm) walkFailed(a Actuator, err error) outcome {
	switch {
	case f.edge:
		if f.tried[f.stand] = true; errors.Is(err, path.ErrNoPath) {
			f.shut[f.stand] = true
		}
		return next
	case f.raised:
		// The field itself comes last, for one that the unit can walk onto
		// from another side.
		err = errFarmNoTrample
	case f.underField(a.Pose().Feet):
		// Only a jump gets the unit up here, and landing would trample the
		// soil, so it works what it can reach from the ground. This is asked
		// once the walk has stopped: where the unit set out from says nothing
		// about how high the field stands.
		f.raised = true
		return next
	}
	if _, ripe := f.ripe(f.cell); ripe {
		f.missed[f.cell] = err
	} else if f.owed {
		f.unreached[f.cell] = true
	}
	f.lastErr, f.phase, f.owed, f.cutting = err, fmNext, false, false
	return next
}

// underField says the unit stands on the ground beside soil a block higher.
func (f *Farm) underField(feet mgl32.Vec3) bool {
	// Rounding up farmland's low top puts feet on the field above its soil.
	x, y, z := int32(math.Floor(float64(feet.X()))), int32(math.Floor(float64(feet.Y())+0.1)), int32(math.Floor(float64(feet.Z())))
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if f.farmland(protocol.BlockPos{x + dx, y, z + dz}) {
				return true
			}
		}
	}
	return false
}

// ground is the world the unit walks in: all of it, or, round a raised field,
// one without the jumps that it will not make there, nor the fence tops once it
// is there.
func (f *Farm) ground() path.Blocks {
	if f.raised {
		return hopless{Blocks: f.world, rails: f.away}
	}
	return f.world
}

// standBeside is the nearest spot to the crop in hand that it can be worked
// from without standing on the field, leaving out those already ruled out.
func (f *Farm) standBeside() (protocol.BlockPos, bool) {
	if len(f.tried) >= farmStands {
		walked := 0
		for c := range f.tried {
			if !f.shut[c] {
				walked++
			}
		}
		if walked >= farmStands {
			return protocol.BlockPos{}, false
		}
	}
	ground := f.ground()
	best, bestD, found := protocol.BlockPos{}, float32(1e30), false
	for dx := int32(-placeSpan); dx <= placeSpan; dx++ {
		for dy := int32(-placeSpan); dy <= placeSpan; dy++ {
			for dz := int32(-placeSpan); dz <= placeSpan; dz++ {
				c := protocol.BlockPos{f.cell.X() + dx, f.cell.Y() + dy, f.cell.Z() + dz}
				if f.tried[c] || f.shut[c] || f.farmland(c) || f.farmland(below(c)) {
					continue
				}
				d := centre(f.cell).Sub(standEye(c)).Len()
				if d >= bestD || d > mineReach-arriveSlack || !path.Standable(ground, c) {
					continue
				}
				best, bestD, found = c, d, true
			}
		}
	}
	return best, found
}

func (f *Farm) cut(a Actuator) outcome {
	if name, known := f.world.Block(f.cell); known && name != f.crop {
		f.harvest++
		f.unsown[f.cell] = true
		f.phase, f.waited, f.owed, f.cutting = fmPickup, 0, true, false
		// The server holds a finished break open, and would destroy the crop
		// sown back into this cell.
		if err := f.abort(a); err != nil {
			return outcome{st: Failed, err: err}
		}
		return outcome{st: Running}
	}
	p := a.Pose()
	yaw, pitch := lookAt(eyeOf(p.Feet), centre(f.cell))
	in := act.Input{Yaw: yaw, Pitch: pitch}
	if f.waited == 0 {
		in.Break = &act.BreakAction{Pos: f.cell, Face: faceToward(f.cell, eyeOf(p.Feet)), Phase: act.BreakStart}
		f.cutting, f.open = true, true
		f.was[f.cell], f.beds[f.cell] = f.crop, true
	} else if f.waited > breakTicks {
		f.lastErr, f.phase, f.cutting = errors.New("a crop did not break"), fmNext, false
		f.missed[f.cell] = f.lastErr
		if err := f.abort(a); err != nil {
			return outcome{st: Failed, err: err}
		}
		return outcome{st: Running}
	}
	f.waited++
	if err := a.Tick(in); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}

func (f *Farm) pickup(a Actuator) outcome {
	if f.waited >= farmPickupTicks {
		f.phase = fmPlant
		return next
	}
	f.waited++
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}

// plant sows the cell with the seed of what grew there. A unit that carries
// none leaves it bare.
func (f *Farm) plant(ctx context.Context, a Actuator, snap belief.Snapshot) outcome {
	if f.sow == nil && (f.nav != nil || (!f.aside && f.inCell(a))) {
		return f.stepAside(a)
	}
	seed := cropSeeds[f.crop]
	if f.sow == nil {
		if !snap.Creative && count(snap, seed) < 1 {
			f.leftBare("no seed")
			f.phase, f.owed = fmNext, false
			return next
		}
		if f.turned(f.cell) {
			if !f.canTill() {
				f.leftBare("turned to dirt and no hoe")
				f.phase, f.owed = fmNext, false
				return next
			}
			f.phase, f.waited, f.clicks = fmTill, 0, 0
			return next
		}
		f.sow = newPlaceAs(f.world, f.self, f.cell, seed, f.crop, f.opts...)
	}
	st, err := f.sow.Step(ctx, a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		f.planted++
		delete(f.unsown, f.cell)
	default:
		var ce cellError
		if ctx.Err() != nil || !errors.As(err, &ce) {
			return outcome{st: Failed, err: err}
		}
		f.lastErr = err
		if errors.Is(err, errReach) {
			f.unreached[f.cell] = true
		}
		f.leftBare(err.Error())
	}
	f.sow, f.phase, f.owed = nil, fmNext, false
	return next
}

// inCell says any part of the unit is in the cell's column.
func (f *Farm) inCell(a Actuator) bool {
	feet, c := a.Pose().Feet, centre(f.cell)
	return math.Abs(float64(feet.X()-c.X())) < 0.8 && math.Abs(float64(feet.Z()-c.Z())) < 0.8
}

func (f *Farm) stepAside(a Actuator) outcome {
	if f.nav == nil {
		to, ok := standNear(f.ground(), f.cell, a.Pose(), farmApart)
		if !ok {
			f.unreached[f.cell] = true
			f.leftBare("no room to stand beside it")
			f.phase, f.owed = fmNext, false
			return next
		}
		f.nav = newNavigator(f.ground(), to, farmStand)
	}
	st, err := f.nav.step(a)
	var te tickError
	switch {
	case errors.As(err, &te):
		return outcome{st: Failed, err: te.err}
	case st == Running:
		return outcome{st: Running}
	}
	f.nav, f.aside = nil, true
	if st == Failed {
		f.unreached[f.cell] = true
		f.leftBare(err.Error())
		f.lastErr, f.phase, f.owed = err, fmNext, false
	}
	return next
}

// leftBare records why a cut cell was not sown, which the counts cannot say.
func (f *Farm) leftBare(why string) {
	if f.log != nil {
		f.log.Info("farm_left_bare", map[string]any{"crop": f.crop, "reason": why})
	}
}

// softStep is an actuator that will not jump with farmland beside the unit's
// feet or below them: landing on it would turn it back to dirt.
type softStep struct {
	Actuator
	world path.Blocks
}

func (s softStep) Tick(in act.Input) error {
	if in.Jump && s.nearFarmland() {
		in.Jump = false
	}
	return s.Actuator.Tick(in)
}

func (s softStep) nearFarmland() bool {
	feet := s.Pose().Feet
	return farmlandNear(s.world, protocol.BlockPos{int32(math.Floor(float64(feet.X()))), int32(math.Floor(float64(feet.Y()))), int32(math.Floor(float64(feet.Z())))})
}

// FarmStore puts what a harvest left over into a chest, holding back the seed
// reserve. With nothing to spare it is done at once.
type FarmStore struct {
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	farm  Skill
	opts  []Option

	steps *Lazy
}

// NewFarmStore deposits the surplus of the farm run before it into the chest.
func NewFarmStore(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, farm Skill, opts ...Option) Skill {
	return &FarmStore{world: world, self: self, chest: chest, farm: farm, opts: opts}
}

// Report is the farm's: a task keeps only its last step's.
func (s *FarmStore) Report() (string, bool) {
	if r, ok := s.farm.(Reporter); ok {
		return r.Report()
	}
	return "", false
}

func (s *FarmStore) Name() string {
	if s.steps != nil {
		return s.steps.Name()
	}
	return "farm_store"
}

func (s *FarmStore) Ready(sn belief.Snapshot) error { return overworld(sn) }

// surplus lists a deposit for each farm item the unit has more of than it
// keeps, in a fixed order.
func (s *FarmStore) surplus(sn belief.Snapshot) []Skill {
	var out []Skill
	for _, it := range []struct {
		name string
		keep int
	}{
		{"wheat", 0}, {"beetroot", 0}, {"poisonous_potato", 0},
		{"wheat_seeds", farmSeedReserve}, {"beetroot_seeds", farmSeedReserve},
		{"carrot", farmSeedReserve}, {"potato", farmSeedReserve},
	} {
		if n := count(sn, it.name) - it.keep; n > 0 {
			d := NewDepositChest(s.world, s.self, s.chest, it.name, n, s.opts...).(*Deposit)
			// The straight way to the chest can lead over a raised bed.
			d.ground = hopless{Blocks: s.world, rails: true}
			out = append(out, d)
		}
	}
	return out
}

func (s *FarmStore) Step(ctx context.Context, a Actuator) (Status, error) {
	if s.steps == nil {
		steps := s.surplus(s.self())
		if len(steps) == 0 {
			return Done, nil
		}
		s.steps = NewLazy("farm_store", s.self, func(belief.Snapshot) ([]Skill, error) { return steps, nil })
	}
	return s.steps.Step(ctx, softStep{Actuator: a, world: s.world})
}

func (s *FarmStore) Stop(a Actuator) {
	if s.steps != nil {
		s.steps.Stop(a)
	}
}

func (s *FarmStore) Resume() {
	if s.steps != nil {
		s.steps.Resume()
	}
}

func (s *FarmStore) Seen() (ChestSeen, bool) {
	if s.steps != nil {
		return s.steps.Seen()
	}
	return ChestSeen{}, false
}
