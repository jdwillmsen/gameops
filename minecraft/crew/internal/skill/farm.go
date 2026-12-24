package skill

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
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
	farmSeedReserve = 16
)

type farmPhase int

const (
	fmNext farmPhase = iota
	fmWalk
	fmBreak
	fmPickup
	fmPlant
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

	cells   []protocol.BlockPos
	built   bool
	idx     int
	phase   farmPhase
	nav     *navigator
	cell    protocol.BlockPos
	crop    string
	waited  int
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
	// sowing is the second pass, over farmland standing empty.
	sowing  bool
	left    int
	lastErr error
}

// NewFarm farms the crops in the plot, whose y range holds the crop cells.
func NewFarm(world path.Blocks, self func() belief.Snapshot, plot Area, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Farm{world: world, self: self, plot: plot, log: o.log, opts: opts}
}

func (f *Farm) Name() string { return "farm" }

// Progress counts crops harvested.
func (f *Farm) Progress() int { return f.harvest }

// Report says what the run did.
func (f *Farm) Report() (string, bool) {
	if f.harvest == 0 && f.planted == 0 && f.left == 0 {
		return "nothing was ripe", true
	}
	msg := fmt.Sprintf("harvested %d, replanted %d", f.harvest, f.planted)
	if f.left > 0 {
		msg += fmt.Sprintf(", left %d bare", f.left)
	}
	return msg, true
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
	if f.phase != fmNext {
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
				return next
			}
		}
		if f.sowing {
			break
		}
		f.sowing, f.idx = true, 0
	}
	for _, c := range f.cells {
		if f.bare(c) {
			f.left++
		}
	}
	if f.harvest == 0 && f.planted == 0 && f.lastErr != nil {
		return outcome{st: Failed, err: fmt.Errorf("farming: %w", f.lastErr)}
	}
	if f.log != nil {
		f.log.Info("farm_done", map[string]any{"harvested": f.harvest, "replanted": f.planted, "bare": f.left})
	}
	return outcome{st: Done}
}

func (f *Farm) bare(c protocol.BlockPos) bool {
	name, known := f.world.Block(c)
	return known && name == "air" && f.farmland(below(c))
}

// sowable is the crop to sow in an empty cell, if the unit carries its seed.
func (f *Farm) sowable(c protocol.BlockPos) (string, bool) {
	if !f.bare(c) {
		return "", false
	}
	snap := f.self()
	crop := f.cropFor(c, snap)
	if crop == "" || (!snap.Creative && count(snap, cropSeeds[crop]) < 1) {
		f.crop = crop
		f.leftBare("no seed for it")
		return "", false
	}
	return crop, true
}

// cropFor reads what belongs in an empty cell from the plot around it: the
// crop of a row or column through the cell that holds only one kind, else the
// nearest crop. A plot with none takes the only kind of seed the unit carries.
func (f *Farm) cropFor(c protocol.BlockPos, snap belief.Snapshot) string {
	var line [2]struct {
		crop  string
		n     int
		mixed bool
	}
	nearest, best := "", int32(math.MaxInt32)
	for _, o := range f.cells {
		name, known := f.world.Block(o)
		if _, crop := cropSeeds[name]; !known || !crop || o.Y() != c.Y() {
			continue
		}
		dx, dz := o.X()-c.X(), o.Z()-c.Z()
		if d := max(dx, -dx) + max(dz, -dz); d < best {
			nearest, best = name, d
		}
		for i, on := range [2]bool{dz == 0, dx == 0} {
			if l := &line[i]; on {
				l.mixed = l.mixed || (l.crop != "" && l.crop != name)
				l.crop, l.n = name, l.n+1
			}
		}
	}
	row, col := line[0], line[1]
	switch {
	case row.n > 0 && !row.mixed && (col.mixed || row.n >= col.n):
		return row.crop
	case col.n > 0 && !col.mixed:
		return col.crop
	case nearest != "":
		return nearest
	}
	var carried []string
	for crop, seed := range cropSeeds {
		if count(snap, seed) > 0 {
			carried = append(carried, crop)
		}
	}
	if len(carried) == 1 {
		return carried[0]
	}
	return ""
}

func (f *Farm) walk(a Actuator) outcome {
	if f.nav == nil {
		// Farmland stops short of a full block, so feet on it are in its
		// own cell, not the crop's.
		f.nav = newNavigator(f.world, below(f.cell), farmStand)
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
		// One cell out of reach must not end the harvest.
		f.lastErr, f.phase, f.owed, f.cutting = err, fmNext, false, false
		return next
	}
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

func (f *Farm) cut(a Actuator) outcome {
	if name, known := f.world.Block(f.cell); known && name != f.crop {
		f.harvest++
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
	} else if f.waited > breakTicks {
		f.lastErr, f.phase, f.cutting = errors.New("a crop did not break"), fmNext, false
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
		f.sow = newPlaceAs(f.world, f.self, f.cell, seed, f.crop, f.opts...)
	}
	st, err := f.sow.Step(ctx, a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		f.planted++
	default:
		var ce cellError
		if ctx.Err() != nil || !errors.As(err, &ce) {
			return outcome{st: Failed, err: err}
		}
		f.lastErr = err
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
		to, ok := standNear(f.world, f.cell, a.Pose(), farmApart)
		if !ok {
			f.leftBare("no room to stand beside it")
			f.phase, f.owed = fmNext, false
			return next
		}
		f.nav = newNavigator(f.world, to, farmStand)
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
	x, y, z := int32(math.Floor(float64(feet.X()))), int32(math.Floor(float64(feet.Y()))), int32(math.Floor(float64(feet.Z())))
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-2); dy <= 0; dy++ {
			for dz := int32(-1); dz <= 1; dz++ {
				if name, known := s.world.Block(protocol.BlockPos{x + dx, y + dy, z + dz}); known && name == "farmland" {
					return true
				}
			}
		}
	}
	return false
}

// FarmStore puts what a harvest left over into a chest, holding back the seed
// reserve. With nothing to spare it is done at once.
type FarmStore struct {
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	opts  []Option

	steps *Lazy
}

// NewFarmStore deposits the surplus of a farm into the chest.
func NewFarmStore(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, opts ...Option) Skill {
	return &FarmStore{world: world, self: self, chest: chest, opts: opts}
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
			out = append(out, NewDepositChest(s.world, s.self, s.chest, it.name, n, s.opts...))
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
