package worldview

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/pkg/worldview/worldviewtest"
)

// batch puts each pair; a nil value deletes the key.
func batch(pairs ...[2]any) *leveldb.Batch {
	b := new(leveldb.Batch)
	for _, p := range pairs {
		if p[1] == nil {
			b.Delete([]byte(p[0].(string)))
			continue
		}
		b.Put([]byte(p[0].(string)), []byte(p[1].(string)))
	}
	return b
}

func contents(t *testing.T, db *leveldb.DB) map[string]string {
	t.Helper()
	it := db.NewIterator(nil, nil)
	defer it.Release()
	out := map[string]string{}
	for it.Next() {
		out[string(it.Key())] = string(it.Value())
	}
	if err := it.Error(); err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range names(t, dir) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(data)
	}
	return out
}

func flushed(t *testing.T) string {
	t.Helper()
	return worldviewtest.World(t, map[string][]byte{"kept": []byte("table"), "changed": []byte("table"), "deleted": []byte("table")})
}

// big spans several log blocks, so it is stored in fragments.
var big = strings.Repeat("x", 3*blockSize)

func serverLog(t *testing.T, dir string) string {
	t.Helper()
	path := worldviewtest.NewestLog(t, dir)
	worldviewtest.WriteLog(t, path, 1,
		batch([2]any{"changed", "first"}, [2]any{"deleted", nil}, [2]any{"new", "first"}),
		batch([2]any{"new", big}, [2]any{"changed", "second"}),
		batch([2]any{"last", "v"}),
	)
	return path
}

var replayed = map[string]string{"kept": "table", "changed": "second", "new": big, "last": "v"}

func TestOpenReplaysEveryBatchInOrder(t *testing.T) {
	for name, open := range map[string]func(string, string) (*leveldb.DB, func(), error){"linked": Open, "still": OpenStill} {
		t.Run(name, func(t *testing.T) {
			dir := flushed(t)
			serverLog(t, dir)
			before := snapshot(t, dir)
			db, done, err := open(dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if got := contents(t, db); !maps.Equal(got, replayed) {
				t.Errorf("keys = %d: changed=%q deleted=%q new=%d bytes", len(got), got["changed"], got["deleted"], len(got["new"]))
			}
			if _, err := db.Get([]byte("deleted"), nil); err != leveldb.ErrNotFound {
				t.Errorf("deleted key: %v", err)
			}
			done()
			if !maps.Equal(before, snapshot(t, dir)) {
				t.Error("the world directory changed")
			}
		})
	}
}

// The server starts a new log while the old one is still being flushed, so a
// world can hold two, and the newer one wins.
func TestOpenReplaysTwoLogsOldestFirst(t *testing.T) {
	dir := flushed(t)
	older := serverLog(t, dir)
	worldviewtest.WriteLog(t, filepath.Join(filepath.Dir(older), "999999.log"), 2, batch([2]any{"changed", "newer"}, [2]any{"last", nil}))
	db, done, err := Open(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	got := contents(t, db)
	if got["changed"] != "newer" || got["last"] != "" || got["new"] != big {
		t.Errorf("changed=%q last=%q new=%d bytes", got["changed"], got["last"], len(got["new"]))
	}
}

func TestOpenLeavesOutAWriteCutOffAtTheEndOfTheNewestLog(t *testing.T) {
	for name, cut := range map[string]func([]byte) []byte{
		"inside the payload": func(b []byte) []byte { return b[:len(b)-2] },
		"inside the header":  func(b []byte) []byte { return append(b, 1, 2, 3) },
		"zeros":              func(b []byte) []byte { return append(b, make([]byte, 64)...) },
		"between fragments":  func(b []byte) []byte { return b[:2*blockSize] },
		"a bad last record": func(b []byte) []byte {
			b[len(b)-1] ^= 0xff
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := flushed(t)
			path := serverLog(t, dir)
			rewrite(t, path, cut)
			db, done, err := Open(dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if got := contents(t, db); got["changed"] == "table" || got["deleted"] != "" {
				t.Errorf("the whole batches were lost: changed=%q deleted=%q", got["changed"], got["deleted"])
			}
		})
	}
}

func rewrite(t *testing.T, path string, change func([]byte) []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, change(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesADamagedLog(t *testing.T) {
	// The first batch is at the start of the log, with another after it.
	for name, damage := range map[string]func([]byte){
		"checksum": func(b []byte) { b[headerSize+1] ^= 0xff },
		// Past the end of the file, but within the block.
		"a length past the end": func(b []byte) { b[5] = 0x70 },
		"zeroed":                func(b []byte) { clear(b[:headerSize]) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := flushed(t)
			path := worldviewtest.NewestLog(t, dir)
			worldviewtest.WriteLog(t, path, 1, batch([2]any{"new", "first"}), batch([2]any{"last", "v"}))
			rewrite(t, path, func(b []byte) []byte {
				damage(b)
				return b
			})
			work := t.TempDir()
			_, done, err := Open(dir, work)
			if err == nil {
				done()
				t.Fatal("a damaged log opened")
			}
			if !strings.Contains(err.Error(), "damaged record") {
				t.Errorf("err = %v", err)
			}
			if left := names(t, work); len(left) != 0 {
				t.Errorf("the view was left behind: %v", left)
			}
		})
	}
}

func TestOpenRefusesACutLogWithANewerOneAfterIt(t *testing.T) {
	dir := flushed(t)
	path := serverLog(t, dir)
	rewrite(t, path, func(b []byte) []byte { return b[:len(b)-2] })
	worldviewtest.WriteLog(t, filepath.Join(filepath.Dir(path), "999999.log"), 9, batch([2]any{"newer", "v"}))
	if _, done, err := Open(dir, t.TempDir()); err == nil {
		done()
		t.Fatal("opened with writes missing from the middle")
	}
}

// A crash between creating the next log and recording it in the manifest
// leaves the old one cut short with an empty one after it.
func TestOpenReadsACutLogWithOnlyEmptyOnesAfterIt(t *testing.T) {
	for name, newer := range map[string][]byte{"no bytes": {}, "zeros": make([]byte, 64)} {
		t.Run(name, func(t *testing.T) {
			dir := flushed(t)
			path := serverLog(t, dir)
			rewrite(t, path, func(b []byte) []byte { return b[:len(b)-2] })
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), "999999.log"), newer, 0o600); err != nil {
				t.Fatal(err)
			}
			db, done, err := Open(dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if got := contents(t, db); got["changed"] != "second" || got["last"] != "" {
				t.Errorf("changed=%q last=%q, want every whole batch", got["changed"], got["last"])
			}
		})
	}
}
