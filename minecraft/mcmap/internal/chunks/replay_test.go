package chunks

import (
	"context"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/pkg/worldview/worldviewtest"
)

func TestScanSeesWhatTheServerWouldReplayFromItsLog(t *testing.T) {
	// Chunk keys: x, z as little-endian int32, then the version tag.
	gone := "\x01\x00\x00\x00\x01\x00\x00\x00,"
	added := "\x02\x00\x00\x00\x02\x00\x00\x00,"
	dir := worldviewtest.World(t, map[string][]byte{gone: {1}})
	batch := new(leveldb.Batch)
	batch.Put([]byte(added), []byte{1})
	batch.Delete([]byte(gone))
	worldviewtest.WriteLog(t, worldviewtest.NewestLog(t, dir), 1, batch)

	got, err := Scan(context.Background(), dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[Pos{Overworld, 2, 2}]; !ok || len(got) != 1 {
		t.Errorf("chunks = %v, want only the one the log added", got)
	}
}
