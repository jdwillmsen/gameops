package path

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// Roam floods out from where a unit stands. far says it can get distance cells
// away over the ground, or has more room than a search covers. Otherwise it is
// shut in, and cells is everywhere it can get to.
func Roam(b Blocks, x, y, z float32, distance int32) (cells []protocol.BlockPos, far bool) {
	return roam(newView(b), x, y, z, distance, defaultMaxNodes, neighbours)
}

// roam is Roam over the moves that moves gives, ending as far once it has more
// than limit cells.
func roam(v *view, x, y, z float32, distance int32, limit int, moves func(*view, *node) []move) (cells []protocol.BlockPos, far bool) {
	y = v.settle(x, y, z)
	from := protocol.BlockPos{floor32(x), floor32(y + slack), floor32(z)}
	seen := map[protocol.BlockPos]bool{from: true}
	queue := []*node{{pos: from, y: y, x: x, z: z}}
	cells = []protocol.BlockPos{from}
	for i := 0; i < len(queue); i++ {
		for _, m := range moves(v, queue[i]) {
			if seen[m.pos] {
				continue
			}
			if max(m.pos.X()-from.X(), from.X()-m.pos.X(), m.pos.Z()-from.Z(), from.Z()-m.pos.Z()) >= distance || len(cells) >= limit {
				return cells, true
			}
			seen[m.pos] = true
			cells = append(cells, m.pos)
			queue = append(queue, &node{pos: m.pos, y: m.y, x: centre(m.pos.X()), z: centre(m.pos.Z())})
		}
	}
	return cells, false
}

// shutInCells is more cells than a pit or a small room holds.
const shutInCells = 256

// ShutIn says a unit at (x, y, z) has only a few cells it can get to and a wall
// on every side of them, as at the bottom of a pit. A unit up on a ledge has few
// cells too, but open air beside them. It says no where a block it would have to
// know is unknown.
func ShutIn(b Blocks, x, y, z float32) bool {
	cells, far := roam(newView(b), x, y, z, shutInCells, shutInCells, anyMoves)
	if far {
		return false
	}
	reached := map[[2]int32]bool{}
	for _, c := range cells {
		reached[[2]int32{c.X(), c.Z()}] = true
	}
	for _, c := range cells {
		for _, d := range dirs[:4] {
			x, z := c.X()+d[0], c.Z()+d[1]
			if !reached[[2]int32{x, z}] && !walled(b, protocol.BlockPos{x, c.Y(), z}) {
				return false
			}
		}
	}
	return true
}

// anyMoves is neighbours with every leap the body can make, whatever a miss
// would lead to: finding that out is a search of its own, and can take most of
// a tick.
func anyMoves(v *view, at *node) []move {
	out := walks(v, at)
	for _, l := range v.candidates(at) {
		out = append(out, l.move)
	}
	return out
}

// walled says a block stands in the way of a body going into c, at its feet or
// its head, and that both are known.
func walled(b Blocks, c protocol.BlockPos) bool {
	blocked := false
	for dy := range int32(2) {
		name, known := b.Block(protocol.BlockPos{c.X(), c.Y() + dy, c.Z()})
		if !known {
			return false
		}
		blocked = blocked || !Passable(name) && !Water(name)
	}
	return blocked
}
