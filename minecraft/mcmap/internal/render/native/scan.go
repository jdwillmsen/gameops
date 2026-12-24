package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers"
)

const (
	// tagSubChunk marks a chunk record that holds blocks.
	tagSubChunk = 0x2f
	// stateFile is what each tile was last drawn from.
	stateFile = "native.tiles.json"
)

// worldScan is what one snapshot of a world holds, read once for all the
// maps drawn from it.
type worldScan struct {
	stamp   string
	present map[chunks.Dimension]map[chunks.Pos]bool
	// digest changes when anything a chunk's picture is drawn from does:
	// its blocks or its biomes.
	digest map[chunks.Pos]uint64
	biomes *biomes.World
}

// scan walks the database, unless its files are those of the last walk.
// stamp names those files and has to have been taken before db was opened on
// them: taken after, a change in between would file the old reading under the
// new name, and it would never be read again.
func (r *Renderer) scan(ctx context.Context, db *leveldb.DB, stamp string) (*worldScan, error) {
	var err error
	if r.last != nil && r.last.stamp == stamp {
		return r.last, nil
	}
	// Dropped first, so that the old reading and the new are not both held.
	r.last = nil
	s := &worldScan{stamp: stamp, present: map[chunks.Dimension]map[chunks.Pos]bool{}, digest: map[chunks.Pos]uint64{}}
	it := db.NewIterator(nil, nil)
	defer it.Release()
	h := sha256.New()
	var sum [sha256.Size]byte
	for n := 0; it.Next(); n++ {
		if n%16384 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		k := it.Key()
		pos, tag, ok := chunks.RecordOf(k)
		if !ok || (tag != tagSubChunk && tag != biomes.TagData3D) {
			continue
		}
		h.Reset()
		h.Write(k)
		h.Write(it.Value())
		// Added rather than chained, so that the order records come in
		// does not matter.
		s.digest[pos] += binary.LittleEndian.Uint64(h.Sum(sum[:0]))
		if tag == tagSubChunk {
			if s.present[pos.Dim] == nil {
				s.present[pos.Dim] = map[chunks.Pos]bool{}
			}
			s.present[pos.Dim][pos] = true
		}
	}
	if err := it.Error(); err != nil {
		return nil, fmt.Errorf("reading the world: %w", err)
	}
	if s.biomes, err = biomes.ScanBiomes(ctx, db, time.Now()); err != nil {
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

// signature names everything the zoom-0 tile at at is drawn from: what is
// looked at, its own chunks, and the row and column to its north and west
// that light its edges.
func (s *worldScan) signature(spec layers.Spec, at image.Point) string {
	h := sha256.New()
	fmt.Fprint(h, spec.Cut, spec.Thickness)
	var b [8]byte
	for z := at.Y*tileChunks - 1; z < (at.Y+1)*tileChunks; z++ {
		for x := at.X*tileChunks - 1; x < (at.X+1)*tileChunks; x++ {
			binary.LittleEndian.PutUint64(b[:], s.digest[chunks.Pos{Dim: spec.Dim, X: int32(x), Z: int32(z)}])
			h.Write(b[:])
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}

type tileState struct {
	Signature string `json:"s"`
	// Drawn is whether there was anything on it, and so a file.
	Drawn bool `json:"d"`
	// Written is when that file was written, in nanoseconds.
	Written int64 `json:"w,omitempty"`
}

type drawnState struct {
	// Build is the program that drew: another may draw the same chunks
	// differently.
	Build string               `json:"build"`
	Tiles map[string]tileState `json:"tiles"`
}

// lastDrawn is what the tiles under out were drawn from, empty when that is
// not known or a different program drew them.
func (r *Renderer) lastDrawn(out string) drawnState {
	if r.build == "" {
		r.build = buildDigest()
	}
	var state drawnState
	raw, err := os.ReadFile(filepath.Join(out, stateFile))
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Build != r.build {
		return drawnState{Build: r.build}
	}
	return state
}

// buildDigest names the running program. One that cannot be read is given a
// name no other run has, which redraws everything rather than nothing.
func buildDigest() string {
	unknown := Version + " " + time.Now().String()
	path, err := os.Executable()
	if err != nil {
		return unknown
	}
	f, err := os.Open(path)
	if err != nil {
		return unknown
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return unknown
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}

func forget(out string) error {
	if err := os.Remove(filepath.Join(out, stateFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func remember(out string, state drawnState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return write(filepath.Join(out, stateFile), raw)
}

func key(at image.Point) string { return fmt.Sprintf("%d,%d", at.X, at.Y) }

// pngEnd is the chunk every whole PNG finishes with.
var pngEnd = []byte{0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82}

// whole is whether a tile's file is there from start to end, told from its
// last bytes, and when it was written: decoding every tile that is reused
// would cost more than the drawing saved. A file that cannot be opened or
// read to tell is an error.
func whole(path string) (written int64, ok bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < int64(len(pngEnd)) {
		return 0, false, err
	}
	end := make([]byte, len(pngEnd))
	if _, err := f.ReadAt(end, info.Size()-int64(len(end))); err != nil {
		return 0, false, err
	}
	if !bytes.Equal(end, pngEnd) {
		return 0, false, nil
	}
	return info.ModTime().UnixNano(), true, nil
}
