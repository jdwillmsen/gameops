package repair

import (
	"testing"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/pkg/worldview/worldviewtest"
)

func TestOpenWorldSeesWhatTheServerWouldReplayFromItsLog(t *testing.T) {
	dir := worldviewtest.World(t, map[string][]byte{"other": {1}})
	batch := new(leveldb.Batch)
	batch.Put(chunkKey(0, 0, tagChunkVersion, 0), []byte{40})
	worldviewtest.WriteLog(t, worldviewtest.NewestLog(t, dir), 1, batch)

	r, err := OpenWorld(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if ok, err := r.chunkExists(0, 0); err != nil || !ok {
		t.Errorf("chunkExists = %v, %v, want the chunk the log holds", ok, err)
	}
}
