package path

import (
	"container/heap"
	"slices"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Harmful reports whether a block, given its name without the namespace, hurts
// or traps a unit that stands on it or in it. The planner keeps the body out of
// these and never takes one for a floor.
func Harmful(name string) bool {
	switch name {
	case "lava", "flowing_lava", "fire", "soul_fire", "magma", "cactus", "campfire", "soul_campfire",
		"powder_snow", "sweet_berry_bush", "wither_rose",
		// The End's ways out: one takes the unit from where it was working.
		"end_portal", "end_gateway":
		return true
	}
	return false
}

// passThrough reports whether a hazard has no collision, so the body stands
// inside it rather than on or against it.
func passThrough(name string) bool {
	switch name {
	case "fire", "soul_fire", "powder_snow", "sweet_berry_bush", "wither_rose",
		"end_portal", "end_gateway":
		return true
	}
	return false
}

// snares reports whether a block holds a unit that is in it, without hurting
// it.
func snares(name string) bool { return name == "web" }

// endangered reports whether a unit with its feet at (x, y, z) has its body in
// a hazard or a cobweb, or nothing but hazard to hold it up.
func (v *view) endangered(x, y, z float32) bool {
	bs := v.gather(1, x, z, x, z, floor32(y)-1, floor32(y+bodyH))
	if g, ok := groundIn(bs, x, z, y, 0); !ok || y-g > stepHeight+slack {
		return true
	}
	return v.inside(x, y, z, catches)
}

func catches(name string) bool { return Harmful(name) || snares(name) }

// Caught reports whether the body of a unit with its feet at (x, y, z) reaches
// into a hazard or a cobweb, so that where it is will not do as a place to stop.
func Caught(b Blocks, x, y, z float32) bool { return newView(b).inside(x, y, z, catches) }

// inside reports whether the body of a unit with its feet at (x, y, z) reaches
// into a block that is picks out.
func (v *view) inside(x, y, z float32, is func(string) bool) bool {
	for cx := floor32(x - halfW + slack); cx <= floor32(x+halfW-slack); cx++ {
		for cz := floor32(z - halfW + slack); cz <= floor32(z+halfW-slack); cz++ {
			for cy := floor32(y + slack); cy <= floor32(y+bodyH-slack); cy++ {
				if name, known := v.b.Block(protocol.BlockPos{cx, cy, cz}); known && is(name) {
					return true
				}
			}
		}
	}
	return false
}

// escapeLeg is the way from a hazard to the nearest cell that is safe to stand
// in, crossing hazard as ordinary ground. It goes no further, so that being in
// a hazard is never a short cut through it.
func escapeLeg(b Blocks, safe *view, start *node, maxNodes int) ([]protocol.BlockPos, *node, bool) {
	v := newView(b)
	v.escaping = true
	end, ok := search(v, start, maxNodes,
		func(protocol.BlockPos) float64 { return 0 },
		func(c protocol.BlockPos) bool { _, ok := safe.footing(c); return ok })
	if !ok {
		return nil, nil, false
	}
	leg := unwind(end)
	if end.parent == nil {
		// Already over a safe cell, which it has only to get to the middle of.
		leg = []protocol.BlockPos{end.pos}
	}
	return slices.Clip(leg), end, true
}

// searcher is an A* search that can be run a slice at a time.
type searcher struct {
	v     *view
	h     func(protocol.BlockPos) float64
	done  func(protocol.BlockPos) bool
	nodes map[protocol.BlockPos]*node
	open  queue
	// expanded is how many nodes have been expanded so far.
	expanded int
}

func newSearcher(v *view, start *node, h func(protocol.BlockPos) float64, done func(protocol.BlockPos) bool) *searcher {
	start.f = h(start.pos)
	s := &searcher{v: v, h: h, done: done, nodes: map[protocol.BlockPos]*node{start.pos: start}}
	heap.Push(&s.open, start)
	return s
}

// run expands up to slice more nodes, never more than maxNodes in all. It
// returns the node that met done, or over when there is nothing left to do.
func (s *searcher) run(slice, maxNodes int) (end *node, over bool) {
	for used := 0; s.open.Len() > 0; {
		if used >= slice {
			return nil, false
		}
		cur := heap.Pop(&s.open).(*node)
		if s.done(cur.pos) {
			return cur, true
		}
		if cur.closed {
			continue
		}
		cur.closed = true
		if s.expanded++; s.expanded > maxNodes {
			break
		}
		used++
		for _, m := range neighbours(s.v, cur) {
			n, seen := s.nodes[m.pos]
			if seen && n.closed {
				continue
			}
			g := cur.g + m.cost
			if seen && g >= n.g {
				continue
			}
			if !seen {
				n = &node{pos: m.pos, y: m.y, x: centre(m.pos.X()), z: centre(m.pos.Z())}
				s.nodes[m.pos] = n
			}
			n.g, n.f, n.parent = g, g+s.h(m.pos), cur
			if seen {
				heap.Fix(&s.open, n.index)
			} else {
				heap.Push(&s.open, n)
			}
		}
	}
	return nil, true
}

// search expands from start, cheapest first, until a cell is done.
func search(v *view, start *node, maxNodes int, h func(protocol.BlockPos) float64, done func(protocol.BlockPos) bool) (*node, bool) {
	end, _ := newSearcher(v, start, h, done).run(maxNodes+1, maxNodes)
	return end, end != nil
}
