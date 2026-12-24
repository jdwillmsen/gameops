package native

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"time"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
)

// tagSubChunk marks a chunk record that holds blocks.
const tagSubChunk = 0x2f

// worldScan is what one snapshot of a world holds, read once for all the
// maps drawn from it.
type worldScan struct {
	stamp   string
	present map[chunks.Dimension]map[chunks.Pos]bool
	biomes  *biomes.World
}

// scan reads the database's chunks and biomes, unless its files are those of
// the last reading.
func (r *Renderer) scan(ctx context.Context, db *leveldb.DB, dir string) (*worldScan, error) {
	stamp, err := stampOf(dir)
	if err != nil {
		return nil, err
	}
	if r.last != nil && r.last.stamp == stamp {
		return r.last, nil
	}
	// Dropped first, so that the old reading and the new are not both held.
	r.last = nil
	s := &worldScan{stamp: stamp, present: map[chunks.Dimension]map[chunks.Pos]bool{}}
	it := db.NewIterator(nil, nil)
	defer it.Release()
	for n := 0; it.Next(); n++ {
		if n%65536 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pos, tag, ok := chunks.RecordOf(it.Key())
		if !ok || tag != tagSubChunk {
			continue
		}
		if s.present[pos.Dim] == nil {
			s.present[pos.Dim] = map[chunks.Pos]bool{}
		}
		s.present[pos.Dim][pos] = true
	}
	if err := it.Error(); err != nil {
		return nil, fmt.Errorf("reading the world: %w", err)
	}
	if s.biomes, err = biomes.Scan(ctx, db, time.Now(), -1); err != nil {
		return nil, fmt.Errorf("reading biomes: %w", err)
	}
	r.last = s
	return s, nil
}

// stampOf names the database's files as they are now. The mirror only ever
// adds, replaces or removes files, any of which changes the name.
func stampOf(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintln(h, dir)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return "", err
		}
		fmt.Fprintln(h, e.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return string(h.Sum(nil)), nil
}
