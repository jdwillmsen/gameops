package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"
	"github.com/df-mc/goleveldb/leveldb/opt"
)

// Bedrock's LevelDB flushes while writes continue, so a live log holds batches
// older than the manifest's last sequence. C++ LevelDB replays them all;
// goleveldb drops them as corrupt. world therefore lays every log batch over
// the tables itself, and never lets goleveldb open a world for writing.
type world struct {
	db   *leveldb.DB
	log  map[string][]byte // nil value: deleted
	keys []string          // sorted keys of log
}

type manifest struct{ logNum, nextFile, lastSeq uint64 }

func readManifest(dir string) (manifest, error) {
	var m manifest
	cur, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil {
		return m, err
	}
	err = readRecords(filepath.Join(dir, strings.TrimSpace(string(cur))), func(b []byte) error {
		var bad bool
		num := func() uint64 {
			v, n := binary.Uvarint(b)
			if n <= 0 {
				bad = true
				b = nil
				return 0
			}
			b = b[n:]
			return v
		}
		str := func() {
			l := num()
			if l > uint64(len(b)) {
				bad = true
				b = nil
				return
			}
			b = b[l:]
		}
		for len(b) > 0 {
			switch tag := num(); tag {
			case 1:
				str()
			case 2:
				m.logNum = num()
			case 3:
				m.nextFile = num()
			case 4:
				m.lastSeq = num()
			case 5:
				num()
				str()
			case 6:
				num()
				num()
			case 7:
				num()
				num()
				num()
				str()
				str()
			case 9:
				num()
			default:
				return fmt.Errorf("unknown manifest tag %d", tag)
			}
		}
		if bad {
			return errors.New("malformed manifest record")
		}
		return nil
	})
	return m, err
}

// liveLogs returns the logs the server would replay, oldest first.
func liveLogs(dir string, m manifest) ([]string, uint64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var nums []uint64
	names := map[uint64]string{}
	var highest uint64
	for _, e := range entries {
		stem, ext, _ := strings.Cut(e.Name(), ".")
		stem = strings.TrimPrefix(stem, "MANIFEST-")
		n, err := strconv.ParseUint(stem, 10, 64)
		if err != nil {
			continue
		}
		highest = max(highest, n)
		if ext == "log" && n >= m.logNum {
			nums = append(nums, n)
			names[n] = filepath.Join(dir, e.Name())
		}
	}
	slices.Sort(nums)
	out := make([]string, len(nums))
	for i, n := range nums {
		out[i] = names[n]
	}
	return out, highest, nil
}

type replay struct {
	w   *world
	seq uint64
}

func (r replay) Put(k, v []byte) { r.w.log[string(k)] = append([]byte{}, v...) }
func (r replay) Delete(k []byte) { r.w.log[string(k)] = nil }

// logEnd replays the logs into w and returns the highest sequence in use.
func (w *world) replayLogs(dir string) (m manifest, end, highestFile uint64, err error) {
	m, err = readManifest(dir)
	if err != nil {
		return
	}
	logs, highestFile, err := liveLogs(dir, m)
	if err != nil {
		return
	}
	end = m.lastSeq
	for _, p := range logs {
		err = readRecords(p, func(b []byte) error {
			if len(b) < 12 {
				return errors.New("short batch")
			}
			seq := binary.LittleEndian.Uint64(b)
			count := binary.LittleEndian.Uint32(b[8:])
			var batch leveldb.Batch
			if err := batch.Load(b[12:]); err != nil {
				return err
			}
			if batch.Len() != int(count) {
				return fmt.Errorf("batch says %d records, holds %d", count, batch.Len())
			}
			end = max(end, seq+uint64(count))
			return batch.Replay(replay{w: w, seq: seq})
		})
		if err != nil {
			return
		}
	}
	return
}

func openWorld(dir string) (*world, error) {
	db, err := leveldb.OpenFile(dir, &opt.Options{
		ReadOnly:       true,
		ErrorIfMissing: true,
		Compression:    opt.FlateCompression,
		Strict:         opt.StrictBlockChecksum | opt.StrictReader | opt.StrictJournalChecksum,
	})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	w := &world{db: db, log: map[string][]byte{}}
	if _, _, _, err := w.replayLogs(dir); err != nil {
		db.Close()
		return nil, err
	}
	for k := range w.log {
		w.keys = append(w.keys, k)
	}
	slices.Sort(w.keys)
	return w, nil
}

func (w *world) close() { w.db.Close() }

// get returns nil for an absent key; a stored empty value is not nil.
func (w *world) get(key []byte) ([]byte, error) {
	if v, ok := w.log[string(key)]; ok {
		return v, nil
	}
	v, err := w.db.Get(key, &opt.ReadOptions{DontFillCache: true})
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil {
		v = []byte{}
	}
	return v, nil
}

// cursor walks a world in key order without holding it in memory.
type cursor struct {
	w  *world
	it interface {
		Next() bool
		Key() []byte
		Value() []byte
		Error() error
		Release()
	}
	i          int
	baseOK     bool
	key, value []byte
}

func (w *world) cursor() *cursor {
	it := w.db.NewIterator(nil, &opt.ReadOptions{DontFillCache: true})
	// value starts non-nil so that an empty first record does not read as absent.
	return &cursor{w: w, it: it, baseOK: it.Next(), value: []byte{}}
}

func (c *cursor) next() bool {
	for {
		logOK := c.i < len(c.w.keys)
		if !c.baseOK && !logOK {
			return false
		}
		order := 0
		switch {
		case !c.baseOK:
			order = 1
		case !logOK:
			order = -1
		default:
			order = bytes.Compare(c.it.Key(), []byte(c.w.keys[c.i]))
		}
		if order < 0 {
			c.key = append(c.key[:0], c.it.Key()...)
			c.value = append(c.value[:0], c.it.Value()...)
			c.baseOK = c.it.Next()
			return true
		}
		k := c.w.keys[c.i]
		v := c.w.log[k]
		c.i++
		if order == 0 {
			c.baseOK = c.it.Next()
		}
		if v == nil {
			continue
		}
		c.key = append(c.key[:0], k...)
		c.value = append(c.value[:0], v...)
		return true
	}
}

func (c *cursor) done() error {
	defer c.it.Release()
	return c.it.Error()
}

func (w *world) each(f func(k, v []byte) error) error {
	c := w.cursor()
	for c.next() {
		if err := f(c.key, c.value); err != nil {
			c.it.Release()
			return err
		}
	}
	return c.done()
}

// Replaced by tests, which cannot make either call fail for real.
var (
	openDir = os.Open
	syncDir = (*os.File).Sync
)

// appendLog writes the batch as a new log after every existing one. No existing
// file is opened for writing: the server replays the new log on its next start,
// and until then deleting it restores the database byte for byte. One journal
// record holds the whole batch, so a torn write applies nothing.
func appendLog(dir string, batch *leveldb.Batch) (string, error) {
	if err := inUse(dir); err != nil {
		return "", err
	}
	scratch := &world{log: map[string][]byte{}}
	m, end, highest, err := scratch.replayLogs(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%06d.log", max(highest+1, m.nextFile+1)))
	// Written under a name no replay reads, so a stopped write leaves no log.
	// Each append has its own, so two at once cannot replace each other's batch.
	f, err := os.CreateTemp(dir, "chunkfill-*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	// The server must be able to read the log; CreateTemp makes it private.
	if err := f.Chmod(0o644); err != nil {
		return "", err
	}
	head := binary.LittleEndian.AppendUint64(nil, end+1)
	head = binary.LittleEndian.AppendUint32(head, uint32(batch.Len()))
	jw := journal.NewWriter(f)
	rec, err := jw.Next()
	if err == nil {
		_, err = rec.Write(append(head, batch.Dump()...))
	}
	if err == nil {
		err = jw.Close()
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		return "", err
	}
	// Opened before publishing: failing after it would hide a log that is there.
	d, err := openDir(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	// Link rather than rename: it cannot replace a log that is already there.
	if err := os.Link(tmp, path); err != nil {
		return "", err
	}
	if err := syncDir(d); err != nil {
		return path, fmt.Errorf("the changes are already in %s, but its directory did not sync: %w", path, err)
	}
	return path, nil
}
