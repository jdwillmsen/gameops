package path

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// Roam floods out from where a unit stands. far says it can get distance cells
// away over the ground, or has more room than a search covers. Otherwise it is
// shut in, and cells is everywhere it can get to.
func Roam(b Blocks, x, y, z float32, distance int32) (cells []protocol.BlockPos, far bool) {
	v := newView(b)
	y = v.settle(x, y, z)
	from := protocol.BlockPos{floor32(x), floor32(y + slack), floor32(z)}
	seen := map[protocol.BlockPos]bool{from: true}
	queue := []*node{{pos: from, y: y, x: x, z: z}}
	cells = []protocol.BlockPos{from}
	for i := 0; i < len(queue); i++ {
		for _, m := range neighbours(v, queue[i]) {
			if seen[m.pos] {
				continue
			}
			if max(m.pos.X()-from.X(), from.X()-m.pos.X(), m.pos.Z()-from.Z(), from.Z()-m.pos.Z()) >= distance || len(cells) >= defaultMaxNodes {
				return cells, true
			}
			seen[m.pos] = true
			cells = append(cells, m.pos)
			queue = append(queue, &node{pos: m.pos, y: m.y, x: centre(m.pos.X()), z: centre(m.pos.Z())})
		}
	}
	return cells, false
}
