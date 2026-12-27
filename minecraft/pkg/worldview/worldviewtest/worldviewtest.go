// Package worldviewtest makes small worlds whose write-ahead log looks the
// way a running Bedrock server leaves it.
package worldviewtest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"
)

// World writes entries to a new world and flushes them into its tables, so
// the manifest has moved past their sequence numbers and the log left open is
// empty. The directory is returned.
func World(t testing.TB, entries map[string][]byte) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "db")
	// The second open is what flushes: recovering the first one's log turns
	// it into a table.
	for _, write := range []bool{true, false} {
		db, err := leveldb.OpenFile(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range entries {
			if !write {
				break
			}
			if err := db.Put([]byte(k), v, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "LOCK")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// NewestLog is the path of the world's highest-numbered log.
func NewestLog(t testing.TB, dir string) string {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(logs) == 0 {
		t.Fatalf("no log in %s: %v", dir, err)
	}
	slices.Sort(logs)
	return logs[len(logs)-1]
}

// WriteLog replaces the log at path with one holding the batches, the first
// starting at sequence seq. A Bedrock server flushes while writes continue,
// so its log holds batches numbered below what the manifest records; seq 1
// stands for that.
func WriteLog(t testing.TB, path string, seq uint64, batches ...*leveldb.Batch) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	w := journal.NewWriter(f)
	for _, b := range batches {
		head := binary.LittleEndian.AppendUint64(nil, seq)
		head = binary.LittleEndian.AppendUint32(head, uint32(b.Len()))
		rec, err := w.Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rec.Write(append(head, b.Dump()...)); err != nil {
			t.Fatal(err)
		}
		seq += uint64(b.Len())
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}
