// Package blocks keeps the blocks a crew unit has been told about. It is the
// only place that asks the server for sub-chunks, so skills see the world
// whether or not the camera is running.
package blocks

import (
	"strings"
	"sync"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/subchunk"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// heightRange is the lowest and highest block of the Overworld or the End, the
// dimensions the store keeps.
func heightRange(dimension int32) (lo, hi int32) {
	if dimension == packet.DimensionEnd {
		return 0, 255
	}
	return -64, 319
}

// keeps reports whether chunks of a dimension are stored. The Nether's never
// are: a unit there is not supported, and must not plan or fight on them.
func (s *Store) keeps(dimension int32) bool {
	return dimension == s.dim && dimension != packet.DimensionNether
}

// airHash is the network hash of air, which materialises an all-air section
// when a block is placed in it. It is a hash of the block's name and states,
// so it does not move between server versions.
const airHash uint32 = 3690217760

// Names resolves a network block hash. ok is false for a hash the table does
// not know, which the store reports as an unknown block.
type Names interface {
	BlockName(hash uint32) (name string, ok bool)
}

// StateNames is what a Names may also offer: the block's states, which decide
// its collision shape. Without it State reports no states.
type StateNames interface {
	BlockState(hash uint32) (name string, props map[string]any, ok bool)
}

// PacketWriter is the part of the connection the store needs.
type PacketWriter interface{ WritePacket(packet.Packet) error }

// section is one sub-chunk's layer 0. A nil pointer is a section of air, which
// the server often sends without a payload.
type section struct{ hashes *[subchunk.Size]uint32 }

type Store struct {
	names Names
	limit int

	mu   sync.RWMutex
	subs map[[3]int32]section
	// dim is the dimension the unit stands in.
	dim int32
	// tops is the highest section index the server announced per column. The
	// server sends nothing above a column's highest non-empty section, so those
	// sections are air without ever arriving.
	tops map[[2]int32]int32
	// anchor is the chunk eviction measures from: the centre the server
	// publishes chunks around once it has said so, the latest LevelChunk
	// until then.
	anchor    [2]int32
	anchored  bool
	published bool
}

func New(names Names, maxSubChunks int) *Store {
	return &Store{names: names, limit: maxSubChunks, subs: map[[3]int32]section{}, tops: map[[2]int32]int32{}}
}

// Apply feeds the store a packet the session read. Only LevelChunk writes.
func (s *Store) Apply(pk packet.Packet, w PacketWriter) {
	switch p := pk.(type) {
	case *packet.LevelChunk:
		s.mu.Lock()
		if !s.keeps(p.Dimension) {
			s.mu.Unlock()
			return
		}
		if !s.published {
			s.anchor, s.anchored = p.Position, true
		}
		s.mu.Unlock()
		if req := SubChunkRequest(p); req != nil {
			s.mu.Lock()
			s.tops[[2]int32{p.Position[0], p.Position[1]}] = int32(req.Offsets[len(req.Offsets)-1][1])
			s.mu.Unlock()
			_ = w.WritePacket(req)
		}
	case *packet.NetworkChunkPublisherUpdate:
		// The server centres this on the unit. Chunks arrive in no useful
		// order, so measuring from the latest one evicts the unit's own
		// surroundings first, and the server never resends them.
		s.mu.Lock()
		s.anchor = [2]int32{p.Position.X() >> 4, p.Position.Z() >> 4}
		s.anchored, s.published = true, true
		s.mu.Unlock()
	case *packet.SubChunk:
		s.subChunk(p)
	case *packet.UpdateBlock:
		if p.Layer == 0 {
			s.set(p.Position, p.NewBlockRuntimeID)
		}
	case *packet.UpdateSubChunkBlocks:
		for _, b := range p.Blocks {
			s.set(b.BlockPos, b.BlockRuntimeID)
		}
	case *packet.ChangeDimension:
		s.SetDimension(p.Dimension)
	}
}

// SetDimension starts the store over in the dimension the unit is now in. A
// session needs it too: a unit can join outside the Overworld.
func (s *Store) SetDimension(dimension int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dim = dimension
	s.resetLocked()
}

// Reset forgets every block, for the end of a session or a dimension change.
func (s *Store) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetLocked()
}

func (s *Store) resetLocked() {
	s.subs = map[[3]int32]section{}
	s.tops = map[[2]int32]int32{}
	s.anchored, s.published = false, false
}

// Block returns the block's name without its namespace. known is false for a
// block in a sub-chunk the unit has not received and for a hash the name table
// lacks, so callers can treat both as solid.
func (s *Store) Block(pos protocol.BlockPos) (name string, known bool) {
	name, _, known = s.lookup(pos, false)
	return name, known
}

// Loaded reports whether the sub-chunk holding pos has arrived, which tells a
// block that is still on its way from one the name table lacks.
func (s *Store) Loaded(pos protocol.BlockPos) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, held := s.sectionLocked(pos)
	return held
}

// State is Block plus the block's states, such as a slab's half. props is nil
// when the name table cannot supply them.
func (s *Store) State(pos protocol.BlockPos) (name string, props map[string]any, known bool) {
	return s.lookup(pos, true)
}

func (s *Store) lookup(pos protocol.BlockPos, withState bool) (name string, props map[string]any, known bool) {
	s.mu.RLock()
	sec, held := s.sectionLocked(pos)
	var hash uint32
	if held && sec.hashes != nil {
		hash = sec.hashes[index(pos.X()&15, pos.Y()&15, pos.Z()&15)]
	}
	s.mu.RUnlock()
	if !held {
		return "", nil, false
	}
	if sec.hashes == nil {
		return "air", nil, true
	}
	var n string
	var ok bool
	if sn, has := s.names.(StateNames); has && withState {
		n, props, ok = sn.BlockState(hash)
	} else {
		n, ok = s.names.BlockName(hash)
	}
	if !ok {
		return "", nil, false
	}
	return strings.TrimPrefix(n, "minecraft:"), props, true
}

// sectionLocked returns the section holding pos. One above its column's
// announced top is an all-air section even though it never arrived.
func (s *Store) sectionLocked(pos protocol.BlockPos) (section, bool) {
	cx, sy, cz := pos.X()>>4, pos.Y()>>4, pos.Z()>>4
	if sec, held := s.subs[[3]int32{cx, sy, cz}]; held {
		return sec, true
	}
	if top, ok := s.tops[[2]int32{cx, cz}]; ok && sy > top && sy <= s.ceiling() {
		return section{}, true
	}
	return section{}, false
}

// ceiling is the highest sub-chunk index of the store's dimension.
func (s *Store) ceiling() int32 {
	_, hi := heightRange(s.dim)
	return hi >> 4
}

// BlockHash returns the network hash of the block at pos. A server compares the
// hash a click quotes with its own, so a skill that clicks a block needs it.
func (s *Store) BlockHash(pos protocol.BlockPos) (hash uint32, known bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sec, held := s.sectionLocked(pos)
	switch {
	case !held:
		return 0, false
	case sec.hashes == nil:
		return airHash, true
	}
	return sec.hashes[index(pos.X()&15, pos.Y()&15, pos.Z()&15)], true
}

// index matches subchunk.Layer.Block, which Bedrock orders x, then z, then y.
func index(x, y, z int32) int { return int(x<<8 | z<<4 | y) }

func (s *Store) subChunk(p *packet.SubChunk) {
	s.mu.RLock()
	keep := s.keeps(p.Dimension)
	s.mu.RUnlock()
	if !keep {
		return
	}
	for _, e := range p.SubChunkEntries {
		key := [3]int32{p.Position[0] + int32(e.Offset[0]), p.Position[1] + int32(e.Offset[1]), p.Position[2] + int32(e.Offset[2])}
		switch e.Result {
		case protocol.SubChunkResultSuccessAllAir:
			s.put(key, section{})
		case protocol.SubChunkResultSuccess:
			raw, ok := e.RawPayload.Value()
			if !ok || len(raw) == 0 {
				continue
			}
			sc, err := subchunk.Decode(raw)
			if err != nil {
				continue
			}
			if len(sc.Layers) == 0 {
				s.put(key, section{})
				continue
			}
			l := &sc.Layers[0]
			var h [subchunk.Size]uint32
			for x := 0; x < 16; x++ {
				for z := 0; z < 16; z++ {
					for y := 0; y < 16; y++ {
						h[index(int32(x), int32(y), int32(z))] = l.Block(x, y, z)
					}
				}
			}
			s.put(key, section{&h})
		}
	}
}

func (s *Store) put(key [3]int32, sec section) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[key] = sec
	for len(s.subs) > s.limit {
		s.evictFarthestLocked()
	}
}

// evictFarthestLocked measures from the anchor, so the unit's surroundings
// outlive distant leftovers.
func (s *Store) evictFarthestLocked() {
	var worst [3]int32
	var worstD int64 = -1
	for k := range s.subs {
		var d int64
		if s.anchored {
			dx, dz := int64(k[0]-s.anchor[0]), int64(k[2]-s.anchor[1])
			d = dx*dx + dz*dz
		}
		if d > worstD {
			worst, worstD = k, d
		}
	}
	delete(s.subs, worst)
}

func (s *Store) set(pos protocol.BlockPos, hash uint32) {
	key := [3]int32{pos.X() >> 4, pos.Y() >> 4, pos.Z() >> 4}
	s.mu.Lock()
	defer s.mu.Unlock()
	sec, held := s.sectionLocked(pos)
	if !held {
		return
	}
	if sec.hashes == nil {
		sec.hashes = new([subchunk.Size]uint32)
		for i := range sec.hashes {
			sec.hashes[i] = airHash
		}
		s.subs[key] = sec
	}
	sec.hashes[index(pos.X()&15, pos.Y()&15, pos.Z()&15)] = hash
}

// SubChunkRequest builds the request for a chunk the server announced in
// request mode: the whole column from the world floor to the server's limit.
func SubChunkRequest(p *packet.LevelChunk) *packet.SubChunkRequest {
	limit, ok := p.SubChunkLimit.Value()
	if !ok {
		return nil
	}
	lo, hi := heightRange(p.Dimension)
	floor, ceiling := int(lo>>4), int(hi>>4)
	top := ceiling
	if limit >= 0 && floor+int(limit)-1 < top {
		top = floor + int(limit) - 1
	}
	if top < floor {
		return nil
	}
	offsets := make([]protocol.SubChunkOffset, 0, top-floor+1)
	// Offsets are relative to a base of sub-chunk Y 0.
	for y := floor; y <= top; y++ {
		offsets = append(offsets, protocol.SubChunkOffset{0, int8(y), 0})
	}
	return &packet.SubChunkRequest{
		Dimension: p.Dimension,
		Position:  protocol.SubChunkPos{p.Position[0], 0, p.Position[1]},
		Offsets:   offsets,
	}
}
