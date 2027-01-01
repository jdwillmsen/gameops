package skill

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
)

// farmFetchTries bounds the chest visits of one run: the second is for a stack
// another unit took first.
const farmFetchTries = 2

// seedFetch is the one visit a farm makes for the seed its harvest came up
// short of.
type seedFetch struct {
	world ChestWorld
	chest protocol.BlockPos

	visit Skill
	want  map[string]int
	tries int
	// made says a visit was wanted and is over, and err and full why it may
	// have brought back too little.
	made bool
	full bool
	err  error
	// held is what the chest still had when the visit ended.
	held map[string]int
}

// WithSeedChest has a farm take from the chest the seed it is short of.
func WithSeedChest(world ChestWorld, chest protocol.BlockPos) Option {
	return func(o *options) { o.seeds = &seedFetch{world: world, chest: chest} }
}

// SeedChest is the chest the farm fetches short seed from, if it has one.
func (f *Farm) SeedChest() (protocol.BlockPos, bool) {
	if f.seeds == nil {
		return protocol.BlockPos{}, false
	}
	return f.seeds.chest, true
}

// turned says a bed of this run's plot has gone back to soil that a hoe tills.
func (f *Farm) turned(c protocol.BlockPos) bool {
	if !f.beds[c] {
		return false
	}
	over, known := f.world.Block(c)
	soil, soilKnown := f.world.Block(below(c))
	return known && soilKnown && over == "air" && (soil == "dirt" || soil == "grass_block")
}

func (f *Farm) canTill() bool {
	s := f.self()
	if s.Creative {
		return true
	}
	_, ok := inventory.BestTool(s.Inventory, "hoe", false)
	return ok
}

func (f *Farm) cropAt(c protocol.BlockPos) string {
	if crop := f.was[c]; crop != "" {
		return crop
	}
	return f.sowAs
}

// shortfall is how much of each seed the empty beds take beyond what is carried.
func (f *Farm) shortfall() map[string]int {
	snap := f.self()
	need := map[string]int{}
	if snap.Creative {
		return need
	}
	for _, c := range f.cells {
		crop := f.cropAt(c)
		if crop == "" || !f.bare(c) && !(f.turned(c) && f.canTill()) {
			continue
		}
		need[cropSeeds[crop]]++
	}
	for seed, n := range need {
		if have := count(snap, seed); have < n {
			need[seed] = n - have
		} else {
			delete(need, seed)
		}
	}
	return need
}

// startFetch sets off for the chest when the beds take more than is carried.
func (f *Farm) startFetch() bool {
	s := f.seeds
	if s == nil || s.made {
		return false
	}
	want := f.shortfall()
	if len(want) == 0 {
		return false
	}
	s.want = want
	clear(f.short)
	s.visit = f.newVisit()
	f.phase = fmFetch
	if f.log != nil {
		f.log.Info("farm_fetch_seeds", map[string]any{"want": want})
	}
	return true
}

// restartFetch begins an interrupted visit again from what the bag holds now. A
// transfer the server made but the visit never read the answer to is in the
// bag, and the old visit would take it a second time.
func (f *Farm) restartFetch() {
	s := f.seeds
	if s.want = f.shortfall(); len(s.want) == 0 {
		s.made, s.visit, f.phase = true, nil, fmNext
		return
	}
	s.tries--
	s.visit = f.newVisit()
}

func (f *Farm) newVisit() Skill {
	s := f.seeds
	s.tries++
	w := NewWithdrawChest(s.world, f.self, s.chest, s.want, f.opts...).(*Withdraw)
	// The straight way to the chest can lead over a raised bed.
	w.ground = hopless{Blocks: s.world, rails: true}
	return w
}

// fetch works the chest visit. A chest that cannot be used costs the sowing,
// never the harvest, so it does not fail the farm.
func (f *Farm) fetch(ctx context.Context, a Actuator) outcome {
	s := f.seeds
	st, err := s.visit.Step(ctx, a)
	switch {
	case st == Running:
		return outcome{st: Running}
	case ctx.Err() != nil:
		return outcome{st: Failed, err: ctx.Err()}
	}
	w := s.visit.(*Withdraw)
	for seed, n := range w.Taken() {
		if s.want[seed] -= n; s.want[seed] <= 0 {
			delete(s.want, seed)
		}
	}
	if errors.Is(err, ErrSourceRejected) && s.tries < farmFetchTries {
		s.visit = f.newVisit()
		return next
	}
	seen, _ := w.Seen()
	s.made, s.full, s.held, s.err, s.visit = true, w.Full(), seen.Items, err, nil
	if err != nil && f.log != nil {
		f.log.Info("farm_fetch_failed", map[string]any{"error": err.Error()})
	}
	f.phase, f.away = fmNext, true
	return next
}

// till hoes a bed that turned back to dirt, from beside it.
func (f *Farm) till(a Actuator) outcome {
	soil := below(f.cell)
	if name, _ := f.world.Block(soil); name == "farmland" {
		f.phase = fmPlant
		return next
	}
	give := func(why string) outcome {
		f.untilled[f.cell] = true
		f.leftBare(why)
		f.phase, f.owed = fmNext, false
		return next
	}
	clicker, ok := a.(blockClicker)
	if !ok {
		return give("the unit cannot click a chosen face")
	}
	eye := eyeOf(a.Pose().Feet)
	if f.waited == 0 && centre(soil).Sub(eye).Len() > placeReach {
		f.unreached[f.cell] = true
		return give("out of reach of the hoe")
	}
	// Looking first, then one click, and a second in case the first was lost.
	if f.clicks == 0 && f.waited >= lookTicks || f.clicks == 1 && f.waited >= lookTicks+confirmTicks {
		hoe, ok := inventory.BestTool(f.self().Inventory, "hoe", false)
		switch {
		case !ok && f.self().Creative:
			hoe.Name = hoes[len(hoes)-1]
		case !ok:
			return give("no hoe")
		}
		switch err := clicker.ClickBlock(soil, faces["top"].face, mgl32.Vec3{0.5, 1, 0.5}, hoe.Name); {
		case errors.Is(err, act.ErrItemMoving):
		case err != nil:
			return outcome{st: Failed, err: fmt.Errorf("tilling: %w", err)}
		default:
			f.clicks++
		}
	}
	if f.waited++; f.waited > answerTicks {
		return give("the hoe did not till it")
	}
	yaw, pitch := lookAt(eye, centre(soil))
	if err := a.Tick(act.Input{Yaw: yaw, Pitch: pitch}); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}

// bareWhy says in words why beds were left empty.
func (f *Farm) bareWhy() string {
	snap := f.self()
	short := map[string]bool{}
	dirt, unreached, untilled := 0, 0, 0
	for _, c := range f.cells {
		crop, turned := f.cropAt(c), f.turned(c)
		switch {
		case !turned && !f.bare(c):
		case turned && !f.canTill():
			dirt++
		case f.unreached[c]:
			unreached++
		case turned && f.untilled[c]:
			untilled++
		case crop != "" && !snap.Creative && count(snap, cropSeeds[crop]) < 1:
			short[cropSeeds[crop]] = true
		}
	}
	why := f.shortWhy(slices.Sorted(maps.Keys(short)))
	if dirt > 0 {
		why = append(why, fmt.Sprintf("%d turned to dirt and the unit has no hoe", dirt))
	}
	if unreached > 0 {
		why = append(why, fmt.Sprintf("could not reach %d", unreached))
	}
	if untilled > 0 {
		why = append(why, fmt.Sprintf("%d where the soil could not be tilled", untilled))
	}
	return strings.Join(why, "; ")
}

// shortWhy says for each seed run out of why the chest visit did not cover it.
func (f *Farm) shortWhy(seeds []string) []string {
	s := f.seeds
	if s == nil || !s.made {
		return nil
	}
	var failed, full, none, out []string
	for _, seed := range seeds {
		switch {
		// All that was asked for came, so the chest may well hold more.
		case s.want[seed] == 0:
			out = append(out, seed)
		case s.err != nil:
			failed = append(failed, seed)
		case s.full && s.held[seed] > 0:
			full = append(full, seed)
		default:
			none = append(none, seed)
		}
	}
	var why []string
	say := func(names []string, format string, more ...any) {
		if len(names) > 0 {
			why = append(why, fmt.Sprintf(format, append([]any{strings.Join(names, ", ")}, more...)...))
		}
	}
	say(failed, "no %s, and the chest could not be used: %v", s.err)
	say(full, "no room in the inventory for %s")
	say(none, "no %s in the inventory or the chest")
	say(out, "ran out of %s")
	return why
}

func (f *Farm) Waiting() (string, bool) {
	if f.seeds != nil {
		if w, ok := f.seeds.visit.(Waiter); ok {
			return w.Waiting()
		}
	}
	return "", false
}
