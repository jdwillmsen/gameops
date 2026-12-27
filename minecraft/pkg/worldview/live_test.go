package worldview

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/df-mc/goleveldb/leveldb/journal"

	"github.com/jdwillmsen/gameops/minecraft/pkg/worldview/worldviewtest"
)

// retired is a log number below the one a flushed world's manifest records.
const retired = 1

func writeRetiredLog(t *testing.T, dir string) {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.logNum <= retired {
		t.Fatalf("manifest log number %d leaves no number below it", m.logNum)
	}
	worldviewtest.WriteLog(t, filepath.Join(dir, "000001.log"), 1, batch([2]any{"changed", "retired"}))
}

// setPrevLog adds the record naming a previous log, which only older servers
// write, to the world's manifest.
func setPrevLog(t *testing.T, dir string, num uint64) {
	t.Helper()
	current, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, strings.TrimSpace(string(current)))
	var records [][]byte
	if _, err := readRecords(path, func(b []byte) error {
		records = append(records, slices.Clone(b))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := journal.NewWriter(&out)
	for _, r := range append(records, binary.AppendUvarint([]byte{9}, num)) {
		rec, err := w.Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rec.Write(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenReplaysOnlyTheLiveLogs(t *testing.T) {
	for name, tc := range map[string]struct {
		prevLog uint64
		want    string
	}{
		"a log the manifest has retired": {want: "table"},
		"the manifest's previous log":    {prevLog: retired, want: "retired"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := flushed(t)
			writeRetiredLog(t, dir)
			if tc.prevLog != 0 {
				setPrevLog(t, dir, tc.prevLog)
			}
			db, done, err := Open(dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if got := contents(t, db)["changed"]; got != tc.want {
				t.Errorf("changed = %q, want %q", got, tc.want)
			}
		})
	}
}
