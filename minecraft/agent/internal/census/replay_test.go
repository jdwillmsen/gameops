package census

import (
	"context"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"github.com/jdwillmsen/gameops/minecraft/pkg/worldview/worldviewtest"
)

func TestScanSeesWhatTheServerWouldReplayFromItsLog(t *testing.T) {
	path := writeFixtureWorld(t, []fixtureActor{
		{ID: 1, NBT: map[string]any{"identifier": "minecraft:zombie", "Pos": pos(0, 64, 0)}},
	})
	// Recovering the fixture's log turns it into a table, so the manifest
	// moves past what the log below is numbered.
	db, err := leveldb.OpenFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	payload, err := nbt.MarshalEncoding(
		map[string]any{"identifier": "minecraft:cow", "Pos": pos(32, 64, 32)}, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	batch := new(leveldb.Batch)
	batch.Put(append([]byte("actorprefix"), actorID(2)...), payload)
	// The overworld's one chunk list now names the cow and not the zombie.
	batch.Put(digpKey(0, 0, nil), actorID(2))
	worldviewtest.WriteLog(t, worldviewtest.NewestLog(t, path), 1, batch)

	entities, stats, err := Scan(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entities) != 1 || entities[0].Identifier != "cow" || stats.Orphaned != 1 {
		t.Errorf("entities = %v, orphaned = %d, want the cow alone and the zombie orphaned", entities, stats.Orphaned)
	}
}
