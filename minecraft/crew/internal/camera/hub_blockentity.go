package camera

import (
	"bytes"
	"maps"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// setSectionEntitiesLocked replaces what a sub-chunk's block entities are and
// tells the viewers that have the sub-chunk. A viewer that does not is sent
// them with it.
func (h *Hub) setSectionEntitiesLocked(key [3]int32, next map[uint16]blockEntity) {
	old := h.blockEntities[key]
	// A long walk fills the total cap, so the sub-chunks farthest from the
	// unit make room for nearer ones.
	for h.blockEntityCount-len(old)+len(next) > maxBlockEntities {
		far, ok := h.fartherEntitiesLocked(key)
		if !ok {
			break
		}
		h.setSectionEntitiesLocked(far, nil)
	}
	// With nothing farther to give up, the newcomers are what is left out.
	room := maxBlockEntities - (h.blockEntityCount - len(old))
	for _, held := range []bool{false, true} {
		for cell := range next {
			if len(next) <= room {
				break
			}
			if (old[cell] != nil) == held {
				delete(next, cell)
			}
		}
	}
	if maps.EqualFunc(old, next, func(a, b blockEntity) bool { return bytes.Equal(a, b) }) {
		return
	}
	h.blockEntityCount += len(next) - len(old)
	if len(next) == 0 {
		delete(h.blockEntities, key)
	} else {
		h.blockEntities[key] = next
	}
	m := encodeBlockEntities(key, next)
	h.broadcastLocked(func(v *Viewer) bool { return v.noteEdit(key, m) })
}

// fartherEntitiesLocked is the sub-chunk with block entities farthest from the
// unit, if one lies farther off than key does.
func (h *Hub) fartherEntitiesLocked(key [3]int32) (far [3]int32, ok bool) {
	if h.self == nil {
		return far, false
	}
	snap := h.self.Snapshot()
	if !snap.PositionKnown {
		return far, false
	}
	var at [3]int64
	for i, v := range snap.Position {
		at[i] = int64(math.Floor(float64(v) / 16))
	}
	distance := func(k [3]int32) (d int64) {
		for i := range k {
			step := int64(k[i]) - at[i]
			d += step * step
		}
		return d
	}
	best := distance(key)
	for k := range h.blockEntities {
		if d := distance(k); d > best {
			far, best, ok = k, d, true
		}
	}
	return far, ok
}

// blockActorData is a single block entity changing: a sign being written, a
// banner or head placed.
func (h *Hub) blockActorData(p *packet.BlockActorData) {
	key, cell := cellOf(p.Position.X(), p.Position.Y(), p.Position.Z())
	e, drawn := blockEntityOf(p.NBTData)
	h.mu.Lock()
	defer h.mu.Unlock()
	old := h.blockEntities[key]
	if _, had := old[cell]; !drawn && !had {
		return
	}
	next := maps.Clone(old)
	if next == nil {
		next = map[uint16]blockEntity{}
	}
	switch {
	case !drawn:
		delete(next, cell)
	case len(next) < maxEntitiesPerSub || next[cell] != nil:
		next[cell] = e
	}
	h.setSectionEntitiesLocked(key, next)
}

// dropReplacedEntitiesLocked forgets the block entity of every edited block
// that can no longer show it, so a broken sign takes its text with it.
func (h *Hub) dropReplacedEntitiesLocked(edits []blockEdit) {
	changed := map[[3]int32]map[uint16]blockEntity{}
	for _, edit := range edits {
		key, cell := cellOf(edit.pos.X(), edit.pos.Y(), edit.pos.Z())
		next, ok := changed[key]
		if !ok {
			next = h.blockEntities[key]
		}
		e, has := next[cell]
		if !has || e.kind() == kindOfBlock(h.mats.name(edit.id)) {
			continue
		}
		if !ok {
			next = maps.Clone(next)
			changed[key] = next
		}
		delete(next, cell)
	}
	for key, next := range changed {
		h.setSectionEntitiesLocked(key, next)
	}
}
