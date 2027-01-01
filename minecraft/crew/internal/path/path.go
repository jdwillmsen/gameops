// Package path plans walks over the blocks a crew unit knows. Anything the
// unit has not been told about is treated as solid, so a plan never leads into
// unloaded terrain.
package path

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	defaultMaxNodes = 4096
	maxStepUp       = 1
	maxDrop         = 3
)

// ErrNoPath means no route exists within the search budget.
var ErrNoPath = errors.New("no path")

// ErrOnlyOut is the ErrNoPath that still comes with a plan: there is no way on
// to the goal, and the plan leads the unit out of what it is caught in and no
// further. A caller that only asks whether the goal is reachable needs no more
// than the error; one that walks should walk the plan.
var ErrOnlyOut = fmt.Errorf("%w, only out of the hazard", ErrNoPath)

// Blocks is the part of the block store the planner reads. known is false for
// a block the unit was never told about.
type Blocks interface {
	Block(protocol.BlockPos) (name string, known bool)
}

// Standable reports whether the unit fits at feet: the cells it occupies are
// known, the surface under it holds it, and the space above that surface is
// clear. feet is the cell the feet are in, so a unit on a slab is in the cell
// of the slab.
func Standable(b Blocks, feet protocol.BlockPos) bool {
	_, ok := Footing(b, feet)
	return ok
}

// JumpVeto is a Blocks that rules out some jumps. A plan over one takes no
// jump, up or over a gap, between cells it refuses, and no drop into a place that
// only such a jump leads out of.
type JumpVeto interface {
	NoJump(from, to protocol.BlockPos) bool
}

// RailShy is a Blocks in which the unit keeps off fences, walls and gates: their
// tops are narrow, and it can slip off one into a place it cannot leave, or onto
// what it means to spare. With NoRails a plan never steps up onto one, and
// without it only where there is no other way.
type RailShy interface{ NoRails() bool }

// railCost is the detour, in blocks, that is taken before a step onto a rail. A
// search that spends all its nodes on such detours starts over without it.
const railCost = 64

func (v *view) noJump(from, to protocol.BlockPos) bool {
	j, ok := v.b.(JumpVeto)
	return ok && j.NoJump(from, to)
}

// pitCells is more cells than a place has that a drop can shut the unit into:
// the inside of a composter, or a strip between a bed and a fence. It is fewer
// than the path round a fenced field.
const pitCells = 16

// strands says a move down to a floor at y in cell to ends where the unit is
// stuck: the world keeps it from jumping back up, and it can get to only a few
// cells from there without the one it came from.
func (v *view) strands(at *node, to protocol.BlockPos, y float32) bool {
	if y >= at.y {
		return false
	}
	// What is higher than a step is jumped back up, if that jump is allowed. A
	// lower step down can be into a composter, whose rim is a step up from a
	// slab and a jump from inside.
	if at.y-y > stepHeight && !v.noJump(to, at.pos) {
		return false
	}
	pit, known := v.pits[to]
	if !known {
		pit = v.pit(to, y)
		if v.pits == nil {
			v.pits = map[protocol.BlockPos][]protocol.BlockPos{}
		}
		v.pits[to] = pit
	}
	return pit != nil && !slices.Contains(pit, at.pos)
}

// pit is every cell that a unit at the floor at y in cell c can get to, by foot
// or by a jump it may take, where those are few. It is nil where they are many,
// or where a block beside them is unknown and may be a way out.
func (v *view) pit(c protocol.BlockPos, y float32) []protocol.BlockPos {
	// The leaps weighed here are not the plan's, and must not use up what it may
	// spend on its own.
	v.searched, v.pitSearched = v.pitSearched, v.searched
	cells, far := roam(v, centre(c.X()), y, centre(c.Z()), pitCells, pitCells, func(v *view, n *node) []move {
		return v.offRails(n, append(stays(v, n), allowedLeaps(v, n)...))
	})
	v.searched, v.pitSearched = v.pitSearched, v.searched
	if far {
		return nil
	}
	for _, c := range cells {
		for _, d := range dirs[:4] {
			for dy := range int32(2) {
				if !v.cell(protocol.BlockPos{c.X() + d[0], c.Y() + dy, c.Z() + d[1]}).known {
					return nil
				}
			}
		}
	}
	return cells
}

type node struct {
	pos protocol.BlockPos
	// y is the height of the unit's feet, which a slab or stair leaves
	// between cell boundaries.
	y float32
	// x and z are where the unit stands; the cell's centre except for the
	// node a search starts from.
	x, z   float32
	g, f   float64
	parent *node
	index  int
	closed bool
}

type queue []*node

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i].f < q[j].f }
func (q queue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].index, q[j].index = i, j
}
func (q *queue) Push(x any) {
	n := x.(*node)
	n.index = len(*q)
	*q = append(*q, n)
}
func (q *queue) Pop() any {
	old := *q
	n := old[len(old)-1]
	*q = old[:len(old)-1]
	return n
}

// octile is admissible for 8-way movement with unit orthogonal and sqrt2
// diagonal costs; vertical moves cost the same as flat ones, so ignoring Y
// never overestimates.
func octile(a, b protocol.BlockPos) float64 {
	dx := math.Abs(float64(a.X() - b.X()))
	dz := math.Abs(float64(a.Z() - b.Z()))
	return math.Max(dx, dz) + (math.Sqrt2-1)*math.Min(dx, dz)
}

// Find returns the feet positions from from (excluded) to to (included).
// maxNodes bounds the nodes expanded; zero or less means the default.
//
// The unit is taken to stand wherever from lets it: on the ground of that cell,
// or, in mid-air, on what it falls onto.
func Find(b Blocks, from, to protocol.BlockPos, maxNodes int) ([]protocol.BlockPos, error) {
	v := newView(b)
	from, y := v.landing(from)
	return find(v, from, centre(from.X()), y, centre(from.Z()), to, maxNodes)
}

func centre(c int32) float32 { return float32(c) + 0.5 }

// FindFrom is Find for a unit known to stand with its feet at height y, as one
// does halfway up a stair, where the cell it is in holds no footing of its
// own.
func FindFrom(b Blocks, from protocol.BlockPos, y float32, to protocol.BlockPos, maxNodes int) ([]protocol.BlockPos, error) {
	return find(newView(b), from, centre(from.X()), y, centre(from.Z()), to, maxNodes)
}

// FindFromPos is FindFrom for a unit that is not at its cell's centre. The
// first move is swept from where the unit really is, so one that brushed a
// fence post or a gate, and stands partly in its cell, can still plan its way
// out. A unit in the air is planned from where it will land.
func FindFromPos(b Blocks, x, y, z float32, to protocol.BlockPos, maxNodes int) ([]protocol.BlockPos, error) {
	v := newView(b)
	y = v.settle(x, y, z)
	from := protocol.BlockPos{floor32(x), floor32(y + slack), floor32(z)}
	return find(v, from, x, y, z, to, maxNodes)
}

// Settle is the height a unit at (x, y, z) comes to rest at, so a caller that
// keeps the unit's height beside a plan agrees with where FindFromPos starts.
func Settle(b Blocks, x, y, z float32) float32 { return newView(b).settle(x, y, z) }

// settle is the height a unit at (x, y, z) comes to rest at: its own, if
// something holds it there, else the surface it would fall onto.
func (v *view) settle(x, y, z float32) float32 {
	bs := v.gather(1, x, z, x, z, floor32(y)-maxDrop-1, floor32(y))
	if g, ok := groundIn(bs, x, z, y, 0); ok {
		return g
	}
	return y
}

// find runs a plan to its end in one go.
func find(v *view, from protocol.BlockPos, x, y, z float32, to protocol.BlockPos, maxNodes int) ([]protocol.BlockPos, error) {
	p := newPlanner(v, from, x, y, z, to, maxNodes)
	for {
		if plan, over, err := p.Step(math.MaxInt); over {
			return plan, err
		}
	}
}

// Planner is FindFromPos run a slice at a time, for a caller that cannot spend
// a whole search between two ticks. It gives the plan FindFromPos would.
type Planner struct {
	v        *view
	start    *node
	to       protocol.BlockPos
	maxNodes int
	// out is the way out of a hazard, which the plan begins with.
	out []protocol.BlockPos
	// middle is set once the search has started over from the cell's centre.
	middle *node
	// cut says a search ran out of nodes rather than of cells.
	cut bool
	s   *searcher

	over bool
	plan []protocol.BlockPos
	err  error
}

// NewPlanner plans the way from where a unit is to a cell. A way out of a
// hazard is found here and now; Step searches for the rest.
func NewPlanner(b Blocks, x, y, z float32, to protocol.BlockPos, maxNodes int) *Planner {
	v := newView(b)
	y = v.settle(x, y, z)
	from := protocol.BlockPos{floor32(x), floor32(y + slack), floor32(z)}
	return newPlanner(v, from, x, y, z, to, maxNodes)
}

func newPlanner(v *view, from protocol.BlockPos, x, y, z float32, to protocol.BlockPos, maxNodes int) *Planner {
	if maxNodes <= 0 {
		maxNodes = defaultMaxNodes
	}
	p := &Planner{v: v, maxNodes: maxNodes}
	// A unit caught in something has to move even when it is asked for the cell
	// it is already in, or for one nothing can stand in.
	caught := v.endangered(x, y, z)
	if from == to && !caught {
		return p.done(nil, nil)
	}
	to = v.target(to)
	_, standable := v.footing(to)
	if !standable && !caught {
		return p.done(nil, ErrNoPath)
	}
	if from == to && !caught {
		return p.done(nil, nil)
	}
	start := &node{pos: from, y: y, x: x, z: z}
	if caught {
		leg, end, ok := escapeLeg(v.b, v, start, maxNodes)
		switch {
		case !ok:
			return p.done(nil, ErrNoPath)
		case !standable:
			return p.done(leg, ErrOnlyOut)
		case end.pos == to:
			return p.done(leg, nil)
		}
		p.out, start = leg, &node{pos: end.pos, y: end.y, x: centre(end.pos.X()), z: centre(end.pos.Z())}
	}
	p.start, p.to = start, to
	p.s = p.searchFrom(start)
	return p
}

func (p *Planner) searchFrom(start *node) *searcher {
	// A copy, since the search marks the node it starts from.
	n := *start
	to := p.to
	return newSearcher(p.v, &n,
		func(c protocol.BlockPos) float64 { return octile(c, to) },
		func(c protocol.BlockPos) bool { return c == to })
}

func (p *Planner) done(plan []protocol.BlockPos, err error) *Planner {
	p.over, p.plan, p.err, p.s = true, plan, err, nil
	return p
}

// Step expands up to nodes more. over says the plan and err are final.
func (p *Planner) Step(nodes int) (plan []protocol.BlockPos, over bool, err error) {
	for !p.over {
		before := p.s.expanded
		end, finished := p.s.run(nodes, p.maxNodes)
		if !finished {
			return nil, false, nil
		}
		nodes -= p.s.expanded - before
		p.cut = p.cut || p.s.expanded > p.maxNodes
		switch {
		case end != nil && p.middle != nil:
			p.done(append([]protocol.BlockPos{p.middle.pos}, unwind(end)...), nil)
		case end != nil:
			p.done(append(p.out, unwind(end)...), nil)
		case p.out != nil:
			p.done(p.out, ErrOnlyOut)
		case !p.retryFromMiddle() && !p.retryOverRails():
			p.done(nil, ErrNoPath)
		}
	}
	return p.plan, true, p.err
}

// retryFromMiddle starts the search over from the centre of the unit's cell,
// once, for a unit off to one side: a leap is taken only from near the middle.
func (p *Planner) retryFromMiddle() bool {
	start := p.start
	if p.middle != nil {
		return false
	}
	c, cy, found := p.v.under(start)
	if !found || abs32(start.x-centre(c.X())) <= 0.25 && abs32(start.z-centre(c.Z())) <= 0.25 {
		return false
	}
	p.middle = &node{pos: c, y: cy, x: centre(c.X()), z: centre(c.Z())}
	p.s = p.searchFrom(p.middle)
	return true
}

// retryOverRails starts the search over with a rail no dearer than other ground,
// once, where the detours round it left no nodes for the way over it.
func (p *Planner) retryOverRails() bool {
	if !p.cut || !p.v.railsDear {
		return false
	}
	p.v.railsDear, p.v.railsFree = false, true
	p.middle, p.s = nil, p.searchFrom(p.start)
	return true
}

func unwind(n *node) []protocol.BlockPos {
	var rev []protocol.BlockPos
	for ; n.parent != nil; n = n.parent {
		rev = append(rev, n.pos)
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

type move struct {
	pos  protocol.BlockPos
	y    float32
	cost float64
}

var dirs = [8][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}}

// neighbours are the cells one move away: a walk, a step up or down a ledge
// the unit can step, or a jump or drop. Each is found by walking the unit's
// footprint across and noting where it ends.
func neighbours(v *view, at *node) []move {
	return v.offRails(at, append(walks(v, at), allowedLeaps(v, at)...))
}

// offRails leaves out the moves onto a rail, or makes them dear, as the world
// asks. A unit that is on one already may go on along it.
func (v *view) offRails(at *node, out []move) []move {
	w, ok := v.b.(RailShy)
	if !ok || v.railsFree || v.onRail(at.pos, at.y) {
		return out
	}
	if w.NoRails() {
		return slices.DeleteFunc(out, func(m move) bool { return v.barred(at, m) })
	}
	for i := range out {
		if v.onRail(out[i].pos, out[i].y) {
			out[i].cost += railCost
			v.railsDear = true
		}
	}
	return out
}

// barred says a move steps up onto a rail in a world that never does.
func (v *view) barred(at *node, m move) bool {
	w, ok := v.b.(RailShy)
	return ok && w.NoRails() && v.onRail(m.pos, m.y) && !v.onRail(at.pos, at.y)
}

// onRail says the unit in this cell stands on a block taller than its cell, a
// fence, wall or gate, whose top is narrow enough to slip off.
func (v *view) onRail(c protocol.BlockPos, y float32) bool {
	for _, b := range v.cell(protocol.BlockPos{c.X(), c.Y() - 1, c.Z()}).boxes {
		if abs32(b.hi[1]-y) <= slack && b.hi[1]-b.lo[1] > 1+slack {
			return true
		}
	}
	return false
}

// allowedLeaps are the leaps that the world does not rule out.
func allowedLeaps(v *view, at *node) []move {
	return slices.DeleteFunc(leaps(v, at), func(m move) bool { return v.noJump(at.pos, m.pos) })
}

// walks are the moves that keep the unit on its feet or a ladder, and that do
// not strand it.
func walks(v *view, at *node) []move {
	out := stays(v, at)
	if _, ok := v.b.(JumpVeto); !ok {
		return out
	}
	return slices.DeleteFunc(out, func(m move) bool { return v.strands(at, m.pos, m.y) })
}

// stays are walks, wherever they lead.
func stays(v *view, at *node) []move {
	type sweep struct {
		y  float32
		ok bool
	}
	var swept [len(dirs)]sweep
	var out []move
	for i, d := range dirs {
		tx, tz := at.pos.X()+d[0], at.pos.Z()+d[1]
		// A diagonal cuts a corner, which the box does not survive if either
		// cell beside it stops the unit. The orthogonal moves come first in
		// dirs, so their sweeps are already known.
		if d[0] != 0 && d[1] != 0 && !(swept[dirIndex(d[0], 0)].ok && swept[dirIndex(0, d[1])].ok) {
			continue
		}
		y, jump, ok := edge(v.around(at.x, at.z, at.y, tx, tz), at.x, at.z, at.y, tx, tz)
		// A cobweb takes nearly all of a jump. Only the way out of one ever
		// starts inside it.
		if jump && v.escaping && v.inside(at.x, at.y, at.z, snares) {
			ok = false
		}
		if jump && v.noJump(at.pos, protocol.BlockPos{tx, floor32(y + slack), tz}) {
			ok = false
		}
		swept[i] = sweep{y, ok}
		if !ok {
			continue
		}
		to := protocol.BlockPos{tx, floor32(y + slack), tz}
		if _, standable := v.footing(to); !standable {
			continue
		}
		cost := 1.0
		if d[0] != 0 && d[1] != 0 {
			cost = math.Sqrt2
		}
		out = append(out, move{to, y, cost})
	}
	return append(append(out, climbs(v, at)...), descents(v, at)...)
}

// dirIndex is the position of an orthogonal step in dirs.
func dirIndex(dx, dz int32) int {
	switch {
	case dx > 0:
		return 0
	case dx < 0:
		return 1
	case dz > 0:
		return 2
	}
	return 3
}

// landing is where a unit in cell c ends up standing: the cell itself, or the
// first one below it that holds the unit, since a unit in mid-air falls. A
// cell that is filled only above the unit's step, like a stair's, holds a unit
// standing on its lower half. A column with nothing to stand on within reach
// is taken at face value.
func (v *view) landing(c protocol.BlockPos) (protocol.BlockPos, float32) {
	for d := int32(0); d <= maxDrop; d++ {
		below := protocol.BlockPos{c.X(), c.Y() - d, c.Z()}
		if y, ok := v.footing(below); ok {
			return below, y
		}
	}
	x, z, y := centre(c.X()), centre(c.Z()), float32(c.Y())
	bs := v.gather(1, x, z, x, z, c.Y()-1, c.Y())
	if g, ok := groundIn(bs, x, z, y, stepHeight); ok && g >= y-slack {
		return c, g
	}
	return c, y
}

// target is the cell a path to c should end in. It differs from landing, which
// places a unit that is already somewhere: a goal is never taken through a block
// to whatever lies under it, so one with nowhere to stand stays as asked, to be
// found unreachable.
func (v *view) target(c protocol.BlockPos) protocol.BlockPos {
	for d := int32(0); d <= maxDrop; d++ {
		below := protocol.BlockPos{c.X(), c.Y() - d, c.Z()}
		if _, ok := v.footing(below); ok {
			return below
		}
		if v.stopsAFall(below) {
			break
		}
	}
	return c
}

// stopsAFall reports whether a unit falling down c's column is held by c.
func (v *view) stopsAFall(c protocol.BlockPos) bool {
	cell := v.cell(c)
	name, _ := v.b.Block(c)
	x, z := centre(c.X()), centre(c.Z())
	for _, b := range cell.boxes {
		if cell.known && !Water(name) && touching(b, x, z) {
			return true
		}
	}
	return false
}

// Landing is the cell a unit asked to stand in c ends up in: c itself, the floor
// it would fall to when c hangs over a drop, or the top of the block c holds.
// Otherwise c comes back unchanged. The height is where the unit's feet rest.
func Landing(b Blocks, c protocol.BlockPos) (protocol.BlockPos, float32) {
	v := newView(b)
	to := v.target(c)
	if y, ok := v.footing(to); ok {
		return to, y
	}
	if on := (protocol.BlockPos{c.X(), c.Y() + 1, c.Z()}); v.stopsAFall(c) {
		if y, ok := v.footing(on); ok {
			return on, y
		}
	}
	_, y := v.landing(c)
	return to, y
}

// NeedsJump reports whether the move between two adjacent cells of a plan
// takes a jump, as opposed to a walk or a step up a half block. y is the
// height of the unit's feet in the first cell.
func NeedsJump(b Blocks, from protocol.BlockPos, y float32, to protocol.BlockPos) bool {
	return NeedsJumpFrom(b, centre(from.X()), y, centre(from.Z()), to)
}

// NeedsJumpFrom is NeedsJump for a unit at (x, y, z), which need not be at the
// centre of its cell.
func NeedsJumpFrom(b Blocks, x, y, z float32, to protocol.BlockPos) bool {
	v := newView(b)
	_, jump, ok := edge(v.around(x, z, y, to.X(), to.Z()), x, z, y, to.X(), to.Z())
	if !ok {
		// A move out of a hazard is only possible with it taken as ground.
		v = newView(b)
		v.escaping = true
		_, jump, ok = edge(v.around(x, z, y, to.X(), to.Z()), x, z, y, to.X(), to.Z())
	}
	return ok && jump
}
