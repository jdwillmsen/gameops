package path

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// Route is a search too long to run at once, such as the way round a long wall.
// The caller runs it a slice at a time between its own work. Blocks that change
// while it runs may or may not be seen, so whoever walks the route plans each
// stretch of it again.
type Route struct {
	s        *searcher
	maxNodes int
	over     bool
	plan     []protocol.BlockPos
}

// NewRoute searches from where a unit stands to a cell, expanding at most
// maxNodes in all. Unlike FindFromPos it does not plan a way out of a hazard.
func NewRoute(b Blocks, x, y, z float32, to protocol.BlockPos, maxNodes int) *Route {
	v := newView(b)
	y = v.settle(x, y, z)
	start := &node{pos: protocol.BlockPos{floor32(x), floor32(y + slack), floor32(z)}, y: y, x: x, z: z}
	to = v.target(to)
	s := newSearcher(v, start,
		func(c protocol.BlockPos) float64 { return octile(c, to) },
		func(c protocol.BlockPos) bool { return c == to })
	return &Route{s: s, maxNodes: maxNodes}
}

// Step expands up to nodes more and says whether the search is over. Once it
// is, plan holds the cells from the start (excluded) to the goal (included),
// and err is ErrNoPath if there is no such way within the budget.
func (r *Route) Step(nodes int) (plan []protocol.BlockPos, over bool, err error) {
	if !r.over {
		end, done := r.s.run(nodes, r.maxNodes)
		if !done {
			return nil, false, nil
		}
		r.over = true
		if end != nil {
			r.plan = unwind(end)
		}
		r.s = nil
	}
	if len(r.plan) == 0 {
		return nil, true, ErrNoPath
	}
	return r.plan, true, nil
}
