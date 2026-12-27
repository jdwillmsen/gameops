package skill

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/place"
)

// sow plants a crop: a click on top of the farmland under it. It does not come
// from the placement table, which has no entry for every stem.
var sow = place.Recipe{Support: "bottom", Face: "top", Hit: [3]float32{0.5, 1, 0.5}, Soil: "farmland"}

// maxHoeTrips bounds the trips for a second hoe that a fight or a meal can cut
// short.
const maxHoeTrips = 3

// hoes are the items that till, best first.
var hoes = []string{"netherite_hoe", "diamond_hoe", "iron_hoe", "stone_hoe", "copper_hoe", "golden_hoe", "wooden_hoe"}

// grasses grow back by themselves, so clearing one takes nothing of anyone's.
var grasses = map[string]bool{"short_grass": true, "tall_grass": true, "fern": true, "large_fern": true}

// creativeOnly says nothing can lay the block for this unit: farmland is tilled
// rather than carried, and without a chest there is no hoe, soil or seed.
func (b *Build) creativeOnly(block string) bool {
	return !b.self().Creative && b.spec.Materials == nil && (block == "farmland" || blueprint.Crop(block))
}

// tills says the cell is a bed the unit makes itself, from soil and a hoe.
func (b *Build) tills(c BuildCell) bool { return c.Block == "farmland" && b.survival() }

// hoed says the bed is made from the soil in its cell with a hoe, where it
// stands. A unit that tills makes every bed so. A creative one does where the
// plan's water is beside the bed: cleared to be laid again, the bed would let
// that water out, and down into whatever is under it. So does one on groundwork,
// whose plan does not know where the water is. A unit that is neither
// has no hoe to be had, and would look for one for ever.
func (b *Build) hoed(c BuildCell) bool {
	return b.tills(c) || c.Block == "farmland" && b.self().Creative && (b.groundwork || b.besideWater(c.Pos))
}

// besideWater says water of the plan stands at a side of at.
func (b *Build) besideWater(at protocol.BlockPos) bool {
	planned := b.pool()
	for _, off := range downAndSides[1:] {
		n := protocol.BlockPos{at.X() + off[0], at.Y(), at.Z() + off[2]}
		if name, _ := b.world.Block(n); planned[n] && (name == "water" || name == "flowing_water") {
			return true
		}
	}
	return false
}

// farming says the cell is one a unit outside creative mode leaves out, rather
// than fail on, when it cannot have what the cell takes.
func (b *Build) farming(c BuildCell) bool {
	return b.survival() && (c.Block == "farmland" || c.Block == "water" || blueprint.Crop(c.Block))
}

// soil says what stands at pos can be tilled into a bed.
func (b *Build) soil(pos protocol.BlockPos) bool {
	name, known := b.world.Block(pos)
	return known && (name == "dirt" || name == "grass_block")
}

// lays is what a unit puts in a cell, as item and as block: a bed it will till
// is laid as dirt.
func (b *Build) lays(c BuildCell) (item, block string) {
	if b.tills(c) {
		return "dirt", "dirt"
	}
	return blueprint.Item(c.Block), c.Block
}

// holds says the items include the one named; for the hoe, any hoe.
func holds(items map[string]int, item string) bool {
	if item == blueprint.Hoe {
		return slices.ContainsFunc(hoes, func(h string) bool { return items[h] > 0 })
	}
	return items[item] > 0
}

// needs is what laying the cell takes from the inventory, as the world stands.
func (b *Build) needs(c BuildCell) []string {
	switch {
	case !b.tills(c):
		return []string{blueprint.Item(c.Block)}
	case b.matches(c):
		return nil
	case b.soil(c.Pos):
		return []string{blueprint.Hoe}
	}
	return []string{"dirt", blueprint.Hoe}
}

// carries says the unit holds the item; for the hoe, any hoe.
func (b *Build) carries(item string) bool {
	if item == blueprint.Hoe {
		_, ok := inventory.BestTool(b.self().Inventory, "hoe", false)
		return ok
	}
	return count(b.self(), item) > 0
}

// hoeSpent says the hoes carried have no use left for one more bed, after the
// soil already waiting for them, so nothing should be broken to make one.
func (b *Build) hoeSpent() bool {
	uses := 0
	for _, it := range b.self().Inventory {
		if inventory.ToolKind(it.Name) == "hoe" {
			uses += hoeUses(it)
		}
	}
	waiting := 0
	for _, c := range b.spec.Cells {
		// The dirt under a fruit is a finished bed.
		if c.Block == "farmland" && b.soil(c.Pos) && !b.matches(c) {
			waiting++
		}
	}
	return waiting >= uses
}

// hoeUses is the tills a hoe has left. It breaks on the one that takes its
// damage past what it can take, so a hoe with all of that taken still has one.
// Where the damage cannot be read both numbers are zero and only that one is
// counted: a bed left standing costs less than a block taken down for a bed
// never made.
func hoeUses(it belief.Item) int {
	taken, limit, _ := belief.Damage(it)
	return limit - taken + 1
}

func (b *Build) hoesCarried() int {
	n := 0
	for _, it := range b.self().Inventory {
		if inventory.ToolKind(it.Name) == "hoe" {
			n += it.Count
		}
	}
	return n
}

// replaceHoe fetches a second hoe for a bed the carried one cannot till, and
// leaves the bed as it stands when the chest has none.
func (b *Build) replaceHoe(c BuildCell) outcome {
	switch {
	// A trip still wanted was cut short and is made again.
	case b.hoeTrips > 0 && !b.seekHoe, b.hoeTrips >= maxHoeTrips:
		return b.leaveOut(c, blueprint.Hoe)
	// Fetching from a pillar would mean walking off it.
	case b.perched():
		b.perch.held = append(b.perch.held, b.cur)
		b.stage = bsPick
	default:
		b.hoeTrips++
		b.hoesBefore = b.hoesCarried()
		b.seekHoe, b.stage = true, bsSupply
	}
	return next
}

func (b *Build) lack(item string) {
	if b.lacks == nil {
		b.lacks = map[string]bool{}
	}
	b.lacks[item] = true
	if b.log != nil {
		b.log.Info("build_lacks", map[string]any{"item": item})
	}
}

// equip sees that the unit carries what a farm's cell takes: it fetches what is
// missing, or leaves the cell out when the chest has none. done is false when
// the cell can be worked now.
func (b *Build) equip(c BuildCell) (o outcome, done bool) {
	if blueprint.Crop(c.Block) && b.unsoiled(c) {
		if item := b.noBed[protocol.BlockPos{c.Pos.X(), c.Pos.Y() - 1, c.Pos.Z()}]; item != "" {
			return b.leaveOut(c, item), true
		}
	}
	for _, item := range b.needs(c) {
		switch {
		case b.carries(item):
			continue
		case b.lacks[item]:
			return b.leaveOut(c, item), true
		// Fetching from a pillar would mean walking off it.
		case b.perched():
			b.perch.held = append(b.perch.held, b.cur)
			b.stage = bsPick
		default:
			b.stage = bsSupply
		}
		return next, true
	}
	return outcome{}, false
}

// leaveOut counts a farm cell not laid for want of item, under the block and
// under what was missing.
func (b *Build) leaveOut(c BuildCell, item string) outcome {
	bump(&b.rep.Lacking, item)
	if c.Block == "water" {
		bump(&b.rep.SkippedItem, c.Block)
	} else {
		bump(&b.rep.SkippedState, c.Block)
	}
	if c.Block == "farmland" {
		if b.noBed == nil {
			b.noBed = map[protocol.BlockPos]string{}
		}
		b.noBed[c.Pos] = item
	}
	b.stage = bsPick
	return next
}

// workSoil takes a bed whose soil is in. For a unit that tills, the first turn
// only sets it aside with the crops, which wait for the water; the next one
// tills it. A creative unit comes here only once the water is in.
func (b *Build) workSoil(c BuildCell) outcome {
	if b.survival() && !b.soiled[b.cur] {
		b.markSoiled(b.cur)
		b.sown = append(b.sown, b.cur)
		b.stage = bsPick
		return next
	}
	if !b.approached {
		b.stage = bsApproach
		return next
	}
	// Short grass over the soil stops the hoe. It is cleared with the seed to put
	// there in hand, and by a creative unit with no crop to plant there too.
	over := protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}
	if name, known := b.world.Block(over); known && name != "air" {
		seed := b.seedAt(over)
		switch {
		case seed != "" && (b.self().Creative || b.carries(seed)), b.self().Creative && grasses[name]:
			b.cb = cellBreak{pos: over, name: name}
			b.stage = bsBreak
			return next
		// The unit may have eaten what it fetched.
		case seed != "" && b.toPlant(over) && !b.soughtSeed && !b.lacks[seed] && !b.perched():
			b.soughtSeed, b.stage = true, bsSupply
			return next
		}
	}
	b.stage = bsStepOff
	return next
}

// occupied says something other than the ground, the planned crop or grass stands in the
// cell, or over the soil of a bed.
func (b *Build) occupied(c BuildCell, name string) bool {
	free := func(at protocol.BlockPos, name string) bool {
		return name == "air" || grasses[name] || slices.ContainsFunc(b.spec.Cells, func(p BuildCell) bool {
			return p.Pos == at && p.Block == name
		})
	}
	if c.Block != "farmland" {
		return !b.matches(c) && !free(c.Pos, name)
	}
	over := protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}
	above, known := b.world.Block(over)
	return !b.matches(c) && !b.soil(c.Pos) && name != "air" || known && !free(over, above)
}

// toPlant says the crop at pos is still to be planted, and so is in the load a
// trip takes.
func (b *Build) toPlant(pos protocol.BlockPos) bool {
	return slices.ContainsFunc(slices.Concat(b.queue, b.deferred, b.last, b.sown), func(i int) bool {
		return b.spec.Cells[i].Pos == pos && blueprint.Crop(b.spec.Cells[i].Block)
	})
}

// seedAt is what sows the crop the plan has at pos, or nothing.
func (b *Build) seedAt(pos protocol.BlockPos) string {
	for _, c := range b.spec.Cells {
		if c.Pos == pos && blueprint.Crop(c.Block) {
			return blueprint.Item(c.Block)
		}
	}
	return ""
}

func (b *Build) markSoiled(i int) {
	if b.soiled == nil {
		b.soiled = map[int]bool{}
	}
	b.soiled[i] = true
}

// tillBed clicks the soil with the hoe and waits to see farmland. A hoe that
// breaks on the click has still tilled.
func (b *Build) tillBed(a Actuator, c BuildCell) outcome {
	if b.matches(c) {
		return b.verify(c)
	}
	clicker, ok := a.(blockClicker)
	if !ok {
		return outcome{st: Failed, err: errors.New("the actuator cannot click a chosen face")}
	}
	eye := eyeOf(a.Pose().Feet)
	yaw, pitch := lookAt(eye, centre(c.Pos))
	ck := &b.click
	if !ck.clicked {
		if centre(c.Pos).Sub(eye).Len() > placeReach {
			return b.giveUp(a, fmt.Errorf("%w: the target is out of reach", errReach))
		}
		if ck.looked >= lookTicks {
			hoe, ok := inventory.BestTool(b.self().Inventory, "hoe", false)
			switch {
			// A creative unit takes one as it clicks.
			case !ok && b.self().Creative:
				hoe.Name = hoes[len(hoes)-1]
			case !ok:
				// Lost on the way: reading the cell again fetches another.
				b.stage = bsRead
				return next
			}
			switch err := clicker.ClickBlock(c.Pos, faces["top"].face, mgl32.Vec3{0.5, 1, 0.5}, hoe.Name); {
			case errors.Is(err, act.ErrItemMoving):
			case err != nil:
				return outcome{st: Failed, err: fmt.Errorf("tilling: %w", err)}
			default:
				ck.clicked = true
			}
		}
		ck.looked++
	}
	// One click can be swallowed, and a second on farmland does nothing.
	if ck.clicked && ck.waited == confirmTicks {
		ck.clicked = false
	}
	// Something over the soil can stop a hoe; the bed is not worth the stamp.
	if ck.waited++; ck.waited > answerTicks {
		if b.log != nil {
			b.log.Info("build_till_refused", nil)
		}
		bump(&b.rep.SkippedState, c.Block)
		b.stage = bsPick
		return next
	}
	if err := a.Tick(act.Input{Yaw: yaw, Pitch: pitch}); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}

// bedByBed puts each crop straight after its bed, for a unit that tills: bare
// dry farmland soon turns back to dirt.
func (b *Build) bedByBed(cells []int) []int {
	if !b.survival() {
		return cells
	}
	beds, crops := map[protocol.BlockPos]bool{}, map[protocol.BlockPos]int{}
	for _, i := range cells {
		switch c := b.spec.Cells[i]; {
		case c.Block == "farmland":
			beds[c.Pos] = true
		case blueprint.Crop(c.Block):
			crops[c.Pos] = i
		}
	}
	out := make([]int, 0, len(cells))
	for _, i := range cells {
		c := b.spec.Cells[i]
		if blueprint.Crop(c.Block) && beds[protocol.BlockPos{c.Pos.X(), c.Pos.Y() - 1, c.Pos.Z()}] {
			continue
		}
		out = append(out, i)
		if c.Block != "farmland" {
			continue
		}
		if crop, ok := crops[protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()}]; ok {
			out = append(out, crop)
		}
	}
	return out
}

// fruited says the block found where farmland is planned is the dirt a stem's
// fruit leaves under itself. That is the farm working, and farmland laid there
// again would not last.
func (b *Build) fruited(c BuildCell, found string) bool {
	if c.Block != "farmland" || found != "dirt" {
		return false
	}
	over, known := b.world.Block(protocol.BlockPos{c.Pos.X(), c.Pos.Y() + 1, c.Pos.Z()})
	return known && (over == "pumpkin" || over == "melon_block")
}

// tend notes which count a farmland or crop cell went into, so that one which
// no longer holds can be taken out of it again.
func (b *Build) tend(i int, count *int) {
	if block := b.spec.Cells[i].Block; block != "farmland" && !blueprint.Crop(block) {
		return
	}
	if b.tended == nil {
		b.tended = map[int]*int{}
	}
	b.tended[i] = count
}

// lost takes the beds and crops that no longer hold out of the counts, and
// returns the ones to lay again: dry farmland turns back to dirt, and a fall
// tramples bed and crop. What this unit cannot lay is left as it is, and so is
// a cell already laid again maxClears times; both are counted as skipped.
func (b *Build) lost() []int {
	var out []int
	for _, i := range slices.Sorted(maps.Keys(b.tended)) {
		c := b.spec.Cells[i]
		if _, known := b.world.Block(c.Pos); !known || b.matches(c) {
			continue
		}
		*b.tended[i]--
		delete(b.tended, i)
		if b.creativeOnly(c.Block) || b.relaid[i] >= maxClears {
			bump(&b.rep.SkippedState, c.Block)
			continue
		}
		if b.relaid == nil {
			b.relaid = map[int]int{}
		}
		b.relaid[i]++
		// The water is in, so a bed laid again is tilled at once.
		if c.Block == "farmland" {
			b.markSoiled(i)
		}
		out = append(out, i)
	}
	return out
}

// unsoiled says a crop's cell has no farmland under it.
func (b *Build) unsoiled(c BuildCell) bool {
	name, known := b.world.Block(protocol.BlockPos{c.Pos.X(), c.Pos.Y() - 1, c.Pos.Z()})
	return known && name != "farmland"
}
