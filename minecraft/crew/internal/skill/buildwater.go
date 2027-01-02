package skill

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// roamSpan is how far from the unit a spot to work from is looked for once the
// plain choice of one has failed.
const roamSpan = 4 * placeSpan

var errNotSource = errors.New("the water did not settle as a source")

// waterWalls are the names water stays against. Anything else counts as a way
// out: a block missing here costs a dry cell, a wrong one floods the site.
var waterWalls = map[string]bool{
	"stone": true, "cobblestone": true, "mossy_cobblestone": true, "smooth_stone": true,
	"dirt": true, "coarse_dirt": true, "grass_block": true, "farmland": true, "grass_path": true,
	"andesite": true, "diorite": true, "granite": true, "tuff": true, "deepslate": true,
	"netherrack": true, "obsidian": true, "clay": true, "moss_block": true,
	"glass": true, "brick_block": true, "quartz_block": true, "sandstone": true,
	"sand": true, "gravel": true, "sea_lantern": true,
}

var waterWallSuffixes = []string{
	"_planks", "_log", "_wood", "_bricks", "_concrete", "_terracotta", "_wool",
	"_stained_glass", "_sandstone", "_deepslate", "_andesite", "_diorite", "_granite",
}

func holdsWater(name string) bool {
	if waterWalls[name] {
		return true
	}
	for _, s := range waterWallSuffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// pours says the cell is water the unit can put there itself: from the
// creative inventory, or with a bucket a cell from the materials chest.
func (b *Build) pours(c BuildCell) bool {
	return c.Block == "water" && len(c.States) == 0 && (b.self().Creative || b.spec.Materials != nil)
}

// downAndSides are the ways water leaves a cell.
var downAndSides = [...][3]int32{{0, -1, 0}, {0, 0, -1}, {0, 0, 1}, {-1, 0, 0}, {1, 0, 0}}

// pool is the plan's water cells.
func (b *Build) pool() map[protocol.BlockPos]bool {
	planned := map[protocol.BlockPos]bool{}
	for _, c := range b.spec.Cells {
		if c.Block == "water" {
			planned[c.Pos] = true
		}
	}
	return planned
}

// inTheWay says the unit cannot fill the cell from where it is. A block is kept
// out of its own body. A pour is also made with the body clear of every water
// cell of the plan, which water poured beside it would run into and sweep the
// unit along a channel it cannot climb out of, and from within reach, as the
// walk a placement starts for itself may end in one. Where no dry spot serves,
// as in the middle of a wide pool, a pour is treated as a block is.
func (b *Build) inTheWay(c BuildCell, feet mgl32.Vec3) bool {
	if !b.pours(c) || b.wade {
		// The walk a placement starts for itself takes the nearest spot, way
		// there or not, so in rescue it is not left to make one.
		return bodyIn(feet, c.Pos) || b.rescue && centre(c.Pos).Sub(eyeOf(feet)).Len() > placeReach-arriveSlack
	}
	reach := float32(placeReach - arriveSlack)
	if b.perched() {
		reach = placeReach
	}
	if centre(c.Pos).Sub(eyeOf(feet)).Len() > reach {
		return true
	}
	for p := range b.pool() {
		if bodyIn(feet, p) {
			return true
		}
	}
	return false
}

// dryStandExtra is how many farther dry spots one tick tries when the nearest
// is a drop with no way back. Each costs two path searches of up to 4096 nodes.
const dryStandExtra = 8

// dryStand is the spot to pour c from on dry ground. It must be one the unit
// can walk to and back from, as a drop off a raised pool would leave it outside
// for every cell after, and not an island the water is about to cut off.
// When the nearest spot is a drop the unit cannot climb, a few farther ones
// are tried, nearest first, instead of pouring from the water.
func (b *Build) dryStand(c BuildCell, pose act.Pose) (protocol.BlockPos, bool) {
	b.standSearches = 0
	filled := dry{b.world, b.pool()}
	stands := standsBy(filled, c.Pos, pose, stepOffApart)
	if len(stands) == 0 {
		return protocol.BlockPos{}, false
	}
	stand := stands[0]
	b.standSearches++
	if _, err := path.FindFromPos(b.world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), stand, 0); err != nil {
		return stand, false
	}
	b.standSearches++
	if _, err := path.Find(b.world, stand, cellOf(pose.Feet), 0); err != nil {
		n := len(stands) - 1
		if n > dryStandExtra {
			n = dryStandExtra
		}
		for _, next := range stands[1 : 1+n] {
			if b.dryOK(filled, next, pose) {
				return next, true
			}
		}
		return stand, false
	}
	at := centre(stand)
	_, far := path.Roam(filled, at.X(), float32(stand.Y()), at.Z(), placeSpan)
	return stand, far
}

func (b *Build) dryOK(filled dry, stand protocol.BlockPos, pose act.Pose) bool {
	b.standSearches++
	if _, err := path.FindFromPos(b.world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), stand, 0); err != nil {
		return false
	}
	b.standSearches++
	if _, err := path.Find(b.world, stand, cellOf(pose.Feet), 0); err != nil {
		return false
	}
	at := centre(stand)
	_, far := path.Roam(filled, at.X(), float32(stand.Y()), at.Z(), placeSpan)
	return far
}

// standsBy lists the dry spots standNear would consider, nearest the unit first.
func standsBy(world path.Blocks, t protocol.BlockPos, pose act.Pose, apart float32) []protocol.BlockPos {
	type cand struct {
		p protocol.BlockPos
		d float32
	}
	var all []cand
	for dx := int32(-placeSpan); dx <= placeSpan; dx++ {
		for dy := int32(-placeSpan); dy <= placeSpan; dy++ {
			for dz := int32(-placeSpan); dz <= placeSpan; dz++ {
				c := protocol.BlockPos{t.X() + dx, t.Y() + dy, t.Z() + dz}
				if c.X() == t.X() && c.Z() == t.Z() && (c.Y() == t.Y() || c.Y()+1 == t.Y()) {
					continue
				}
				if centre(t).Sub(standEye(c)).Len() > placeReach-arriveSlack || !path.Standable(world, c) {
					continue
				}
				if apart > 0 && math.Hypot(float64(dx), float64(dz)) < float64(apart) {
					continue
				}
				all = append(all, cand{c, centre(c).Sub(pose.Feet).LenSqr()})
			}
		}
	}
	slices.SortFunc(all, func(a, b cand) int { return cmp.Compare(a.d, b.d) })
	out := make([]protocol.BlockPos, len(all))
	for i, c := range all {
		out[i] = c.p
	}
	return out
}

// dry is the world with the plan's water already in it, so that no spot to
// pour from is picked where water is to go.
type dry struct {
	path.Blocks
	pool map[protocol.BlockPos]bool
}

func (d dry) Block(p protocol.BlockPos) (string, bool) {
	if d.pool[p] {
		return "water", true
	}
	return d.Blocks.Block(p)
}

// State keeps the shapes of the world behind it, which a plain Blocks loses.
func (d dry) State(p protocol.BlockPos) (string, map[string]any, bool) {
	if s, ok := d.Blocks.(path.States); ok && !d.pool[p] {
		return s.State(p)
	}
	name, known := d.Block(p)
	return name, nil, known
}

// contained says water poured at at stays inside the plan: every way out of
// it, and out of the planned water it reaches, ends on a block that is
// standing. A planned wall that was left out is a way out, and so is
// scaffolding, which comes down again.
func (b *Build) contained(at protocol.BlockPos) bool {
	planned := b.pool()
	temporary := map[protocol.BlockPos]bool{}
	if b.journal != nil {
		for _, s := range b.journal.All(b.self().Dimension) {
			temporary[protocol.BlockPos(s.Pos)] = true
		}
	}
	seen, todo := map[protocol.BlockPos]bool{at: true}, []protocol.BlockPos{at}
	for len(todo) > 0 {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, off := range downAndSides {
			n := protocol.BlockPos{p.X() + off[0], p.Y() + off[1], p.Z() + off[2]}
			if planned[n] {
				if !seen[n] {
					seen[n] = true
					todo = append(todo, n)
				}
				continue
			}
			if name, known := b.world.Block(n); !known || temporary[n] || !holdsWater(name) {
				return false
			}
		}
	}
	return true
}

// walled says a block below or beside at is there to take the bucket's click.
// Without one the click would go to the block overhead, which may soak it up.
func (b *Build) walled(at protocol.BlockPos) bool {
	for _, off := range downAndSides {
		name, known := b.world.Block(protocol.BlockPos{at.X() + off[0], at.Y() + off[1], at.Z() + off[2]})
		if known && holdsWater(name) {
			return true
		}
	}
	return false
}

// judgeWater takes a water cell with nothing to click off the queue. One in
// the middle of a pool waits a turn, by which the water round it has usually
// made it a source.
func (b *Build) judgeWater(c BuildCell) bool {
	if !b.pours(c) {
		return false
	}
	switch {
	case b.walled(c.Pos):
		return false
	case b.early:
		b.putBack()
	case b.tried[b.cur]:
		b.rep.Uncontained++
	default:
		b.tried[b.cur] = true
		b.deferred = append(b.deferred, b.cur)
	}
	b.stage = bsPick
	return true
}

// confirmSource holds a poured cell until the world shows a source there:
// water already flowing through it passes for the block the click asked for.
func (b *Build) confirmSource(a Actuator, c BuildCell) outcome {
	if b.matches(c) {
		b.rep.Placed++
		b.stage = bsPick
		return next
	}
	if b.sourced++; b.sourced >= confirmTicks {
		return b.giveUp(a, errNotSource)
	}
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return outcome{st: Failed, err: err}
	}
	return outcome{st: Running}
}

// outlast puts a cell the stamp would fail on behind the rest, for as long as
// the cells between two refusals of it get something built. Nothing here runs
// before that first failure, so no stamp that finishes without it is changed.
func (b *Build) outlast() bool {
	if b.stranded == nil {
		b.stranded = map[int]int{}
	}
	if b.stranded[b.cur] == b.Progress()+1 {
		return false
	}
	b.stranded[b.cur], b.rescue = b.Progress()+1, true
	b.deferred = append(b.deferred, b.cur)
	b.stage = bsPick
	return true
}

// walkable is the nearest spot within reach of c that the unit has a way to,
// which the nearest spot of all need not be. Water is poured from dry ground
// where there is some.
func (b *Build) walkable(c BuildCell, pose act.Pose) (protocol.BlockPos, bool) {
	cells, _ := path.Roam(b.world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), roamSpan)
	pool := b.pool()
	var best protocol.BlockPos
	bestD, bestWet, found := float32(0), false, false
	for _, stand := range cells {
		at := centre(stand)
		feet := mgl32.Vec3{at.X(), float32(stand.Y()), at.Z()}
		if bodyIn(feet, c.Pos) || centre(c.Pos).Sub(standEye(stand)).Len() > placeReach-arriveSlack || !path.Standable(b.world, stand) {
			continue
		}
		wet := b.pours(c) && pool[stand]
		d := at.Sub(pose.Feet).LenSqr()
		if !found || bestWet && !wet || bestWet == wet && d < bestD {
			best, bestD, bestWet, found = stand, d, wet, true
		}
	}
	return best, found
}
