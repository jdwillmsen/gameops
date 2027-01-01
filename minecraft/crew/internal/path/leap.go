package path

import (
	"container/heap"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	// leapCost is above the two cells covered, so a walk as short is taken
	// instead.
	leapCost = 2.5
	// jumpHead is how far above the takeoff the body reaches at the top of a
	// jump.
	jumpHead = 1.25 + bodyH
	// backSearch bounds the cells looked through for a way back from a miss. A
	// way not found within it counts as no way at all.
	backSearch = 512
	// wayFresh is what looking at a cell the first time costs, against one for
	// a cell an earlier check of the same plan already read.
	wayFresh = 4
	// wayBudget is the same bound over every leap one plan weighs, so that
	// ground full of them cannot hold the unit's tick up for long.
	wayBudget = 4 * backSearch * wayFresh
	// climbRank is how many blocks of walking a block of height is worth when
	// choosing where to look next for a way back.
	climbRank = 4
)

// leap is a jump the unit could try, and the floors a miss would leave it on.
type leap struct {
	move   move
	misses []protocol.BlockPos
}

// leaps are the running jumps over a gap one cell wide, straight ahead, onto a
// ledge level with the unit or one block up. One is offered only where the
// gap cannot simply be walked, missing it does no harm, and there is a way
// back from wherever a miss lands.
func leaps(v *view, at *node) []move {
	var out []move
	for _, l := range v.candidates(at) {
		if v.recoverable(at.pos, l) {
			out = append(out, l.move)
		}
	}
	return out
}

// candidates are the leaps from at that the body can make, whatever a miss
// would lead to.
func (v *view) candidates(at *node) []leap {
	// A unit off towards a corner of its cell would take off askew.
	if abs32(at.x-centre(at.pos.X())) > 0.25 && abs32(at.z-centre(at.pos.Z())) > 0.25 {
		return nil
	}
	if v.badTakeoff(at) {
		return nil
	}
	var out []leap
	for _, d := range dirs[:4] {
		gx, gz := at.pos.X()+d[0], at.pos.Z()+d[1]
		gap := v.gather(1, centre(gx), centre(gz), centre(gx), centre(gz), floor32(at.y)-1, floor32(at.y))
		if g, ok := groundIn(gap, centre(gx), centre(gz), at.y, stepHeight); ok && g >= at.y-stepHeight-slack {
			continue
		}
		lx, lz := gx+d[0], gz+d[1]
		to, y, ok := v.ledge(lx, lz, at.y)
		if !ok || v.badFooting(to, y) {
			continue
		}
		// The body has to fit over the whole of the flight, from where the
		// unit really stands, rising to the ledge once past the gap.
		x1, z1 := centre(lx), centre(lz)
		bs := v.gather(1, at.x, at.z, x1, z1, floor32(at.y)-1, floor32(at.y+jumpHead))
		clear := true
		for i := 0; i <= 2*samples && clear; i++ {
			f := float32(i) / (2 * samples)
			feet := at.y
			if f > 0.5 {
				feet = y
			}
			clear = clearIn(bs, at.x+(x1-at.x)*f, at.z+(z1-at.z)*f, feet, at.y+jumpHead)
		}
		if !clear {
			continue
		}
		// A jump that falls short drops into the gap, one that carries too far
		// goes on past the ledge, and a knock sideways drops it beside the gap.
		l := leap{move: move{to, y, leapCost}}
		safe := true
		for _, miss := range [...]struct {
			x, z int32
			y    float32
		}{
			{gx, gz, at.y}, {lx + d[0], lz + d[1], y},
			{gx + d[1], gz + d[0], at.y}, {gx - d[1], gz - d[0], at.y},
		} {
			floor, falls, ok := v.missFloor(miss.x, miss.z, miss.y)
			safe = safe && ok
			if falls {
				l.misses = append(l.misses, floor)
			}
		}
		if safe {
			out = append(out, l)
		}
	}
	return out
}

// unfit reports whether a block spoils a leap taken from it or onto it: it
// shortens or forbids the jump, is trampled by it, or moves the unit in a way
// the movement model does not know.
func unfit(name string) bool {
	switch name {
	case "honey_block", "web", "soul_sand", "farmland", "slime":
		return true
	}
	return name == "ice" || strings.HasSuffix(name, "_ice")
}

// badFooting reports whether the cell c, stood in at feet height y, or the
// block holding the unit up there, is unfit.
func (v *view) badFooting(c protocol.BlockPos, y float32) bool {
	for _, p := range [...]protocol.BlockPos{c, {c.X(), floor32(y - slack), c.Z()}} {
		if name, _ := v.b.Block(p); unfit(name) {
			return true
		}
	}
	return false
}

// badTakeoff looks a cell each way, as a unit takes off over more than its own
// column.
func (v *view) badTakeoff(at *node) bool {
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if v.badFooting(protocol.BlockPos{at.pos.X() + dx, at.pos.Y(), at.pos.Z() + dz}, at.y) {
				return true
			}
		}
	}
	return false
}

// wayCell is one cell of the ground searched for a way back.
type wayCell struct {
	walks []protocol.BlockPos
	leaps []leap
}

// wayQueue holds the cells still to be looked at for a way back, the likeliest
// first: an open floor spreads wider than the search may, in every direction
// but the one that matters.
type wayQueue []wayEntry

type wayEntry struct {
	pos   protocol.BlockPos
	rank  float64
	order int
}

func (q wayQueue) Len() int { return len(q) }
func (q wayQueue) Less(i, j int) bool {
	if q[i].rank != q[j].rank {
		return q[i].rank < q[j].rank
	}
	return q[i].order < q[j].order
}
func (q wayQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *wayQueue) Push(x any)   { *q = append(*q, x.(wayEntry)) }
func (q *wayQueue) Pop() any {
	old := *q
	e := old[len(old)-1]
	*q = old[:len(old)-1]
	return e
}

// recoverable reports whether every floor a miss of l can land on leads back to
// where it was taken or to the ledge it is bound for, walking or by leaps whose
// own misses do too. A miss is looked for in the gap, past the ledge and one
// cell to each side of the gap; a knock that carries the unit further than that
// is not allowed for.
func (v *view) recoverable(from protocol.BlockPos, l leap) bool {
	if len(l.misses) == 0 {
		return true
	}
	key := [2]protocol.BlockPos{from, l.move.pos}
	if known, done := v.ways[key]; done {
		return known
	}
	if v.searched >= wayBudget {
		return false
	}
	cells := map[protocol.BlockPos]*wayCell{}
	seen := map[protocol.BlockPos]bool{from: true, l.move.pos: true}
	todo := &wayQueue{}
	add := func(c protocol.BlockPos) {
		if !seen[c] {
			seen[c] = true
			// The way out is up, and near one end of the leap.
			rank := min(octile(c, from), octile(c, l.move.pos)) + climbRank*float64(max(0, from.Y()-c.Y()))
			heap.Push(todo, wayEntry{pos: c, rank: rank, order: len(seen)})
		}
	}
	for _, c := range l.misses {
		add(c)
	}
	found := false
	check := 32
	for i := 0; i < backSearch && v.searched < wayBudget && todo.Len() > 0 && !found; i++ {
		c := heap.Pop(todo).(wayEntry).pos
		if cell := v.wayCell(c); cell != nil {
			for _, next := range cell.walks {
				add(next)
			}
			for _, next := range cell.leaps {
				add(next.move.pos)
				for _, miss := range next.misses {
					add(miss)
				}
			}
			cells[c] = cell
		}
		// Checked as the search widens, so a short way back costs little, and
		// at doubling sizes, as each check walks all that has been found.
		if i+1 == check || todo.Len() == 0 || i+1 == backSearch || v.searched >= wayBudget {
			found = leadBack(cells, l.misses, from, l.move.pos)
			check *= 2
		}
	}
	// A search the budget cut off has learnt nothing about this leap.
	if !found && v.searched >= wayBudget && todo.Len() > 0 {
		return false
	}
	if v.ways == nil {
		v.ways = map[[2]protocol.BlockPos]bool{}
	}
	v.ways[key] = found
	return found
}

// wayCell is what leads on from c, or nil where nothing can stand. It is read
// once a plan, however many leaps are checked over the same ground, and
// charged to the plan's budget. A walk that strands the unit leads nowhere, so
// it need not be left out, which would be a search inside this one.
func (v *view) wayCell(c protocol.BlockPos) *wayCell {
	cell, seen := v.cellsRead[c]
	cost := 1
	if !seen {
		cost = wayFresh
		if y, ok := v.footing(c); ok {
			n := &node{pos: c, y: y, x: centre(c.X()), z: centre(c.Z())}
			cell = &wayCell{leaps: slices.DeleteFunc(v.candidates(n), func(l leap) bool { return v.barred(n, l.move) })}
			for _, m := range stays(v, n) {
				if !v.barred(n, m) {
					cell.walks = append(cell.walks, m.pos)
				}
			}
		}
		if v.cellsRead == nil {
			v.cellsRead = map[protocol.BlockPos]*wayCell{}
		}
		v.cellsRead[c] = cell
	}
	v.searched = min(v.searched+cost, wayBudget)
	return cell
}

// leadBack reports whether each of floors reaches from or to among cells. A
// leap on the way counts only once every floor it can miss onto gets back to
// its takeoff, to try again, or to from or to, by walks and by leaps already
// counted: so no two leaps ever vouch for each other.
func leadBack(cells map[protocol.BlockPos]*wayCell, floors []protocol.BlockPos, from, to protocol.BlockPos) bool {
	// Cells are numbered, as the graph is walked far too often to hash each
	// step of the way.
	ids := make(map[protocol.BlockPos]int32, 2*len(cells))
	// into is each move counted so far, by where it arrives.
	var into [][]int32
	id := func(c protocol.BlockPos) int32 {
		n, ok := ids[c]
		if !ok {
			n = int32(len(into))
			ids[c], into = n, append(into, nil)
		}
		return n
	}
	type jump struct {
		from, to int32
		misses   []int32
	}
	var waiting []jump
	goals := [2]int32{id(from), id(to)}
	for c, cell := range cells {
		at := id(c)
		for _, next := range cell.walks {
			n := id(next)
			into[n] = append(into[n], at)
		}
		for _, l := range cell.leaps {
			j := jump{from: at, to: id(l.move.pos)}
			for _, miss := range l.misses {
				j.misses = append(j.misses, id(miss))
			}
			waiting = append(waiting, j)
		}
	}
	targets := make([]int32, len(floors))
	for i, c := range floors {
		targets[i] = id(c)
	}

	// home holds the cells that reach from or to, and near, stamped with the
	// walk that found them, those that reach one takeoff.
	home := make([]bool, len(into))
	near := make([]int, len(into))
	var queue []int32
	bringHome := func(c int32) {
		if home[c] {
			return
		}
		home[c] = true
		for queue = append(queue[:0], c); len(queue) > 0; {
			c, queue = queue[len(queue)-1], queue[:len(queue)-1]
			for _, n := range into[c] {
				if !home[n] {
					home[n] = true
					queue = append(queue, n)
				}
			}
		}
	}
	allHome := func(floors []int32) bool {
		for _, c := range floors {
			if !home[c] {
				return false
			}
		}
		return true
	}
	walk := 0
	allBack := func(floors []int32, takeoff int32) bool {
		if allHome(floors) {
			return true
		}
		walk++
		near[takeoff] = walk
		for queue = append(queue[:0], takeoff); len(queue) > 0; {
			c := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			for _, n := range into[c] {
				if near[n] != walk {
					near[n] = walk
					queue = append(queue, n)
				}
			}
		}
		for _, c := range floors {
			if !home[c] && near[c] != walk {
				return false
			}
		}
		return true
	}
	for _, g := range goals {
		bringHome(g)
	}
	for !allHome(targets) {
		left := waiting[:0]
		for _, j := range waiting {
			if !allBack(j.misses, j.from) {
				left = append(left, j)
				continue
			}
			into[j.to] = append(into[j.to], j.from)
			if home[j.to] {
				bringHome(j.from)
			}
		}
		if len(left) == len(waiting) {
			return false
		}
		waiting = left
	}
	return true
}

// under is the cell whose footing holds the unit at n: its own, or for one
// hanging over an edge the nearest its footprint still rests on.
func (v *view) under(n *node) (protocol.BlockPos, float32, bool) {
	var best protocol.BlockPos
	var bestY, bestD float32
	found := false
	for cx := floor32(n.x - halfW + slack); cx <= floor32(n.x+halfW-slack); cx++ {
		for cz := floor32(n.z - halfW + slack); cz <= floor32(n.z+halfW-slack); cz++ {
			c := protocol.BlockPos{cx, n.pos.Y(), cz}
			y, ok := v.footing(c)
			if !ok || abs32(y-n.y) > slack {
				continue
			}
			if d := abs32(centre(cx)-n.x) + abs32(centre(cz)-n.z); !found || d < bestD {
				best, bestY, bestD, found = c, y, d, true
			}
		}
	}
	return best, bestY, found
}

// ledge is the footing in a column that a jump from feet height y can land on.
func (v *view) ledge(x, z int32, y float32) (protocol.BlockPos, float32, bool) {
	for cy := floor32(y+slack) + 1; cy >= floor32(y+slack); cy-- {
		c := protocol.BlockPos{x, cy, z}
		if g, ok := v.footing(c); ok && g >= y-slack && g <= y+jumpRise+slack {
			return c, g, true
		}
	}
	return protocol.BlockPos{}, 0, false
}

// missFloor follows a unit dropping down a column from feet height y. ok says
// it comes to no harm; falls that it ends up below y, on floor. A wall or level
// ground there stops it where it is. An unknown block is no promise of either.
func (v *view) missFloor(x, z int32, y float32) (floor protocol.BlockPos, falls, ok bool) {
	for cy := floor32(y + slack); cy >= floor32(y)-maxDrop-1; cy-- {
		c := protocol.BlockPos{x, cy, z}
		name, known := v.b.Block(c)
		// Water breaks a fall but strands the unit, which cannot plan its way
		// out of it.
		if !known || Harmful(name) || Water(name) {
			return floor, false, false
		}
		top, found := float32(0), false
		for _, b := range v.cell(c).boxes {
			if touching(b, centre(x), centre(z)) && (!found || b.hi[1] > top) {
				top, found = b.hi[1], true
			}
		}
		if !found {
			continue
		}
		switch {
		case y-top > maxDrop+slack:
			return floor, false, false
		case top >= y-slack:
			return floor, false, true
		}
		floor = protocol.BlockPos{x, floor32(top + slack), z}
		_, stands := v.footing(floor)
		return floor, true, stands
	}
	return floor, false, false
}

func abs32(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}
