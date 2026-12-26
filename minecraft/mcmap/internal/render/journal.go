package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/atomicfile"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
)

// uNmINeD draws a world's write-ahead log but leaves it out of the stamp it
// keeps for each tile to decide what to draw again. An edit that is only in
// the log would stay off a tile drawn before until the server next flushed
// the log into a table, so such a tile's stamp is dropped here.

const (
	// journalFile records, under a render's output, what the log held for
	// each tile when it was last drawn, so that an unchanged log redraws
	// nothing.
	journalFile = "journal-tiles.json"
	// A full-scale tile is 16 chunks on a side, and the renderer keeps the
	// stamps of 64 by 64 tiles in one file.
	chunkToTile = 4
	tileToStamp = 6
	// A log record batch starts with its sequence number and length.
	batchHeader = 12
)

// drawnTags are the chunk records a picture is made from: heights and
// biomes, and blocks, each in its current and older form. The rest change as
// a chunk merely ticks.
var drawnTags = []byte{0x2b, 0x2d, 0x2f, 0x30}

type unflushedTiles struct {
	out    string
	digest map[string]string
	// changed counts the tiles the log holds something new for, drawnBefore those
	// of them with a picture already, and dropped the stamps removed for them.
	changed, drawnBefore, dropped int
}

// forgetUnflushed makes the renderer draw again every tile whose records in
// the log of world differ from those it was last drawn with.
func forgetUnflushed(world, dimension, out string) (unflushedTiles, error) {
	digest, err := logDigests(filepath.Join(world, "db"), dimension)
	if err != nil {
		return unflushedTiles{}, err
	}
	before := map[string]string{}
	if raw, err := os.ReadFile(filepath.Join(out, journalFile)); err == nil {
		// An unreadable record only means drawing those tiles once more.
		_ = json.Unmarshal(raw, &before)
	}
	u := unflushedTiles{out: out, digest: digest}
	stale := map[[2]int32][]string{}
	for tile, sum := range digest {
		if before[tile] == sum {
			continue
		}
		var x, z int32
		if _, err := fmt.Sscanf(tile, "%d,%d", &x, &z); err != nil {
			return unflushedTiles{}, err
		}
		file := [2]int32{x >> tileToStamp, z >> tileToStamp}
		stale[file] = append(stale[file], tile+",")
		u.changed++
		if _, err := os.Stat(TilePath(out, "webp", 0, int(x), int(z))); err == nil {
			u.drawnBefore++
		}
	}

	// Before anything is drawn, the record stops claiming what is about to be
	// replaced. Otherwise a render that draws an edit and then fails leaves it
	// there for good if the edit is undone before the next one.
	kept := maps.Clone(before)
	maps.DeleteFunc(kept, func(tile, sum string) bool { return digest[tile] != sum })
	if len(kept) != len(before) {
		if err := saveJournal(out, kept); err != nil {
			return unflushedTiles{}, fmt.Errorf("updating %s: %w", journalFile, withoutPath(err))
		}
	}

	for file, tiles := range stale {
		name := filepath.Join(out, "tiles", "zoom.0", "metadata", fmt.Sprintf("k.%d.%d.csv", file[0], file[1]))
		n, err := dropRows(name, tiles)
		if err != nil {
			return unflushedTiles{}, fmt.Errorf("dropping a tile's stamp: %w", withoutPath(err))
		}
		u.dropped += n
	}
	return u, nil
}

// drawn records the log as drawn. It is for after a render that succeeded.
func (u unflushedTiles) drawn() error {
	if u.out == "" {
		return nil
	}
	if err := saveJournal(u.out, u.digest); err != nil {
		return withoutPath(err)
	}
	return nil
}

func saveJournal(out string, digest map[string]string) error {
	name := filepath.Join(out, journalFile)
	if len(digest) == 0 {
		if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(digest)
	if err != nil {
		return err
	}
	return atomicfile.Write(name, raw)
}

// withoutPath keeps a file's name out of an error that is to be logged: a
// stamp file or a tile is named after where it is in the world.
func withoutPath(err error) error {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err
	}
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Err
	}
	return err
}

// dropRows removes the rows of a stamp file that begin with any of tiles, and
// says how many it removed. A file that is not there holds no stamp to forget.
func dropRows(name string, tiles []string) (int, error) {
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var kept bytes.Buffer
	dropped := 0
	for line := range strings.Lines(string(raw)) {
		if slices.ContainsFunc(tiles, func(tile string) bool { return strings.HasPrefix(line, tile) }) {
			dropped++
			continue
		}
		kept.WriteString(line)
	}
	if dropped == 0 {
		return 0, nil
	}
	return dropped, atomicfile.Write(name, kept.Bytes())
}

// logRecords keeps the latest value of every drawn record of one dimension.
type logRecords struct {
	dimension string
	latest    map[string][sha256.Size]byte
}

func (l logRecords) Put(key, value []byte) { l.record(key, sha256.Sum256(value)) }

func (l logRecords) Delete(key []byte) { l.record(key, [sha256.Size]byte{}) }

func (l logRecords) record(key []byte, sum [sha256.Size]byte) {
	p, tag, ok := chunks.RecordOf(key)
	if ok && p.Dim.Name() == l.dimension && slices.Contains(drawnTags, tag) {
		l.latest[string(key)] = sum
	}
}

// shaded is the tiles, along one axis, that a chunk can change the picture
// of. Shading reaches one pixel across a tile's edge in every direction, so the
// first and last chunks of a tile reach into its neighbours.
func shaded(chunk int32) []int32 {
	tile := chunk >> chunkToTile
	tiles := []int32{tile}
	for _, next := range []int32{chunk - 1, chunk + 1} {
		if over := next >> chunkToTile; over != tile {
			tiles = append(tiles, over)
		}
	}
	return tiles
}

// logDigests sums up, for each full-scale tile named "x,z", what the logs of
// the LevelDB at db hold that shows on it.
func logDigests(db, dimension string) (map[string]string, error) {
	// Glob sorts, and the zero-padded file numbers make that the order the
	// logs were written in.
	logs, err := filepath.Glob(filepath.Join(db, "*.log"))
	if err != nil {
		return nil, err
	}
	records := logRecords{dimension, map[string][sha256.Size]byte{}}
	for _, name := range logs {
		if err := replay(name, records); err != nil {
			return nil, fmt.Errorf("reading %s: %w", filepath.Base(name), withoutPath(err))
		}
	}
	tiles := map[string][]string{}
	for key := range records.latest {
		p, _, _ := chunks.RecordOf([]byte(key))
		for _, x := range shaded(p.X) {
			for _, z := range shaded(p.Z) {
				tile := fmt.Sprintf("%d,%d", x, z)
				tiles[tile] = append(tiles[tile], key)
			}
		}
	}
	digests := make(map[string]string, len(tiles))
	for tile, keys := range tiles {
		slices.Sort(keys)
		sum := sha256.New()
		for _, key := range keys {
			value := records.latest[key]
			fmt.Fprintf(sum, "%d:%s", len(key), key)
			sum.Write(value[:])
		}
		digests[tile] = fmt.Sprintf("%x", sum.Sum(nil))
	}
	return digests, nil
}

// replay reads one log, stopping quietly at a last record that the snapshot
// cut short.
func replay(name string, into leveldb.BatchReplay) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	r := journal.NewReader(f, nil, false, true)
	for {
		record, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(record)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			continue
		}
		if err != nil {
			return err
		}
		if len(raw) < batchHeader {
			continue
		}
		var batch leveldb.Batch
		if err := batch.Load(raw[batchHeader:]); err != nil {
			return err
		}
		if err := batch.Replay(into); err != nil {
			return err
		}
	}
}
