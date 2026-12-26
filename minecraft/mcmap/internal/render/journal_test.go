package render

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/util"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
)

// journalWorld is a world whose writes stay in the log until flushed.
type journalWorld struct {
	t   *testing.T
	dir string
}

func (w journalWorld) do(f func(db *leveldb.DB) error) {
	w.t.Helper()
	db, err := leveldb.OpenFile(filepath.Join(w.dir, "db"), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(f(db), db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func subChunk(dim chunks.Dimension, x, z int32) []byte {
	return append(chunks.RecordKey(chunks.Pos{Dim: dim, X: x, Z: z}, 0x2f), 0)
}

func (w journalWorld) put(key []byte, value string) {
	w.t.Helper()
	w.do(func(db *leveldb.DB) error { return db.Put(key, []byte(value), nil) })
}

// stamps plays the renderer's part: every tile it has drawn holds a stamp,
// and each render leaves one for every tile again.
type stamps struct {
	fakeRun
	out   string
	found string
	fail  bool
}

const (
	drawnStamps = "-5,-4,a,b\n-5,-3,a,b\n-4,-3,a,b\n-1,-1,a,b\n"
	stampFile   = "tiles/zoom.0/metadata/k.-1.-1.csv"
)

func (s *stamps) run(ctx context.Context, bin string, args, env []string) ([]byte, error) {
	raw, _ := os.ReadFile(filepath.Join(s.out, stampFile))
	s.found = string(raw)
	if s.fail {
		return nil, errors.New("boom")
	}
	out, err := s.fakeRun.run(ctx, bin, args, env)
	if err != nil {
		return out, err
	}
	name := filepath.Join(s.out, stampFile)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return nil, err
	}
	return out, os.WriteFile(name, []byte(drawnStamps), 0o644)
}

func journalRender(t *testing.T) (journalWorld, *stamps, func() string) {
	t.Helper()
	u, out := rendering(t, &fakeRun{})
	s := &stamps{out: out, fakeRun: fakeRun{props: true, tiles: map[string]int{"tiles/zoom.0/0/0/tile.0.0.webp": 4096}}}
	u.run = s.run
	w := journalWorld{t, t.TempDir()}
	render := func() string {
		t.Helper()
		if err := u.Render(context.Background(), w.dir, "overworld", out, 0); (err != nil) != s.fail {
			t.Fatalf("Render: %v", err)
		}
		return s.found
	}
	// A chunk of tile -1,-1 flushed to a table, which the renderer sees for
	// itself, and then a first drawing.
	w.put(subChunk(chunks.Overworld, -1, -1), "old")
	w.do(func(db *leveldb.DB) error { return db.CompactRange(util.Range{}) })
	render()
	return w, s, render
}

func TestRender_ForgetsTheStampOfATileEditedOnlyInTheLog(t *testing.T) {
	w, _, render := journalRender(t)

	if got := render(); got != drawnStamps {
		t.Fatalf("with nothing in the log the renderer found %q", got)
	}
	w.put(subChunk(chunks.Overworld, -74, -48), "gold") // tile -5,-3
	if got, want := render(), "-5,-4,a,b\n-4,-3,a,b\n-1,-1,a,b\n"; got != want {
		t.Fatalf("after an edit the renderer found %q, want %q", got, want)
	}
	if got := render(); got != drawnStamps {
		t.Fatalf("with the log unchanged the renderer found %q", got)
	}
	w.put(subChunk(chunks.Overworld, -74, -48), "stone")
	if got, want := render(), "-5,-4,a,b\n-4,-3,a,b\n-1,-1,a,b\n"; got != want {
		t.Fatalf("after a second edit the renderer found %q, want %q", got, want)
	}
}

func TestRender_LogRecordsThatDrawNothingHereForgetNothing(t *testing.T) {
	w, _, render := journalRender(t)

	w.put(subChunk(chunks.Nether, -74, -48), "another dimension")
	w.put(chunks.RecordKey(chunks.Pos{X: -74, Z: -48}, 0x33), "a pending tick")
	key := binary.LittleEndian.AppendUint32(nil, 7)
	w.put(append([]byte("player_"), key...), "not a chunk")
	if got := render(); got != drawnStamps {
		t.Fatalf("the renderer found %q", got)
	}
}

func TestRender_AFailedRenderLeavesTheEditToBeDrawn(t *testing.T) {
	w, s, render := journalRender(t)

	w.put(subChunk(chunks.Overworld, -74, -48), "gold")
	s.fail = true
	render()
	// The renderer may have stamped the tile before it failed.
	if err := os.WriteFile(filepath.Join(s.out, stampFile), []byte(drawnStamps), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fail = false
	if got, want := render(), "-5,-4,a,b\n-4,-3,a,b\n-1,-1,a,b\n"; got != want {
		t.Fatalf("after a failed render the renderer found %q, want %q", got, want)
	}
}
