package render

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/util"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
)

// journalWorld is a made-up world. A write stays in the log only until the
// database is next opened, so what must be in the log together is written in
// one do.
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
	u     *Unmined
	out   string
	found string
	fail  bool
}

const (
	drawnStamps = "-5,-4,a,b\n-5,-3,a,b\n-5,-30,a,b\n-4,-3,a,b\n-1,-1,a,b\n"
	// What is left once the stamp of tile -5,-3 is forgotten.
	withoutEdited = "-5,-4,a,b\n-5,-30,a,b\n-4,-3,a,b\n-1,-1,a,b\n"
	stampFile     = "tiles/zoom.0/metadata/k.-1.-1.csv"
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
	s := &stamps{u: u, out: out, fakeRun: fakeRun{props: true, tiles: map[string]int{"tiles/zoom.0/0/0/tile.0.0.webp": 4096}}}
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
	w.put(subChunk(chunks.Overworld, -72, -40), "gold") // tile -5,-3
	if got, want := render(), withoutEdited; got != want {
		t.Fatalf("after an edit the renderer found %q, want %q", got, want)
	}
	if got := render(); got != drawnStamps {
		t.Fatalf("with the log unchanged the renderer found %q", got)
	}
	w.put(subChunk(chunks.Overworld, -72, -40), "stone")
	if got, want := render(), withoutEdited; got != want {
		t.Fatalf("after a second edit the renderer found %q, want %q", got, want)
	}
}

func TestRender_LogRecordsThatDrawNothingHereForgetNothing(t *testing.T) {
	w, _, render := journalRender(t)

	w.do(func(db *leveldb.DB) error {
		key := binary.LittleEndian.AppendUint32(nil, 7)
		return errors.Join(
			db.Put(subChunk(chunks.Nether, -72, -40), []byte("another dimension"), nil),
			db.Put(chunks.RecordKey(chunks.Pos{X: -72, Z: -40}, 0x33), []byte("a pending tick"), nil),
			db.Put(append([]byte("player_"), key...), []byte("not a chunk"), nil),
		)
	})
	if got := render(); got != drawnStamps {
		t.Fatalf("the renderer found %q", got)
	}
}

func TestRender_ADeletionInTheLogIsAnEdit(t *testing.T) {
	w, _, render := journalRender(t)
	w.put(subChunk(chunks.Overworld, -72, -40), "gold")
	w.do(func(db *leveldb.DB) error { return db.CompactRange(util.Range{}) })
	render()

	w.do(func(db *leveldb.DB) error { return db.Delete(subChunk(chunks.Overworld, -72, -40), nil) })
	if got := render(); got != withoutEdited {
		t.Fatalf("the renderer found %q, want %q", got, withoutEdited)
	}
}

// A render may draw an edit and then fail, and the edit be undone before the
// next one.
func TestRender_AnEditUndoneAfterAFailedRenderIsDrawnAgain(t *testing.T) {
	w, s, render := journalRender(t)
	w.put(subChunk(chunks.Overworld, -72, -40), "gold")
	// Both values have to be in the log each time, so they are read from one.
	gold := snapshotLog(t, w)
	render()

	w.put(subChunk(chunks.Overworld, -72, -40), "stone")
	s.fail = true
	render()
	if err := os.WriteFile(filepath.Join(s.out, stampFile), []byte(drawnStamps), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fail = false
	restoreLog(t, w, gold)
	if got := render(); got != withoutEdited {
		t.Fatalf("the renderer found %q, want %q", got, withoutEdited)
	}
}

func TestRender_ARecordThatCannotBeWrittenDoesNotFailAGoodRender(t *testing.T) {
	w, s, render := journalRender(t)
	// A directory where the record goes: it can be neither read nor replaced.
	if err := os.MkdirAll(filepath.Join(s.out, journalFile, "in the way"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.put(subChunk(chunks.Overworld, -72, -40), "gold")
	for range 2 {
		if got := render(); got != withoutEdited {
			t.Fatalf("the renderer found %q, want the edit drawn again each time", got)
		}
	}
}

func TestRender_SaysWhenThereIsNoStampToDrop(t *testing.T) {
	w, s, render := journalRender(t)
	var said bytes.Buffer
	s.u.Logger = slog.New(slog.NewTextHandler(&said, nil))
	picture := filepath.Join(s.out, "tiles", "zoom.0", "-1", "-1", "tile.-5.-3.webp")
	if err := os.MkdirAll(filepath.Dir(picture), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(picture, []byte("drawn"), 0o644); err != nil {
		t.Fatal(err)
	}

	w.put(subChunk(chunks.Overworld, -72, -40), "gold")
	render()
	if got := said.String(); !strings.Contains(got, "tiles=1 stamps_dropped=1") || strings.Contains(got, "no stamp") {
		t.Fatalf("with a stamp to drop it said %q", got)
	}

	// Ground never drawn has no stamp to drop, and that is not worth saying.
	said.Reset()
	w.put(subChunk(chunks.Overworld, 40, 40), "new ground")
	render()
	if got := said.String(); !strings.Contains(got, "tiles=1 stamps_dropped=0") || strings.Contains(got, "no stamp") {
		t.Fatalf("with a tile never drawn it said %q", got)
	}

	// As after a renderer that writes its stamps some other way.
	said.Reset()
	s.fail = true
	if err := os.WriteFile(filepath.Join(s.out, stampFile), []byte("another format\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.put(subChunk(chunks.Overworld, -72, -40), "stone")
	render()
	got := said.String()
	if !strings.Contains(got, "no stamp to drop") {
		t.Fatalf("with no stamp to drop it said %q", got)
	}
	for _, place := range []string{"-5", "-72", "-40"} {
		if strings.Contains(strings.ReplaceAll(got, s.out, ""), place+",") || strings.Contains(got, "k."+place) {
			t.Fatalf("it named a place: %q", got)
		}
	}
}

// Shading crosses a tile's edge in every direction, so only a chunk in a
// tile's first or last column or row reaches a neighbour. Chunks -80 to -65 by
// -48 to -33 are tile -5,-3.
func TestLogDigests_AChunkOnAnEdgeMarksTheNeighbours(t *testing.T) {
	for _, c := range []struct {
		name string
		x, z int32
		want []string
	}{
		{"middle", -72, -40, []string{"-5,-3"}},
		{"one in from the edges", -79, -34, []string{"-5,-3"}},
		{"north", -72, -48, []string{"-5,-3", "-5,-4"}},
		{"south", -72, -33, []string{"-5,-2", "-5,-3"}},
		{"west", -80, -40, []string{"-5,-3", "-6,-3"}},
		{"east", -65, -40, []string{"-4,-3", "-5,-3"}},
		{"north-west", -80, -48, []string{"-5,-3", "-5,-4", "-6,-3", "-6,-4"}},
		{"north-east", -65, -48, []string{"-4,-3", "-4,-4", "-5,-3", "-5,-4"}},
		{"south-west", -80, -33, []string{"-5,-2", "-5,-3", "-6,-2", "-6,-3"}},
		{"south-east", -65, -33, []string{"-4,-2", "-4,-3", "-5,-2", "-5,-3"}},
		{"across zero", -1, 0, []string{"-1,-1", "-1,0", "0,-1", "0,0"}},
	} {
		w := journalWorld{t, t.TempDir()}
		w.put(subChunk(chunks.Overworld, c.x, c.z), "gold")
		got := slices.Sorted(maps.Keys(digests(t, filepath.Join(w.dir, "db"))))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: marked %v, want %v", c.name, got, c.want)
		}
	}
}

// The renderer keeps the stamps of 64 by 64 tiles in a file, named by which
// such square it is.
func TestRender_FindsAStampInItsOwnFile(t *testing.T) {
	w, s, render := journalRender(t)
	files := map[string]string{"k.0.0.csv": "63,63,a,b\n", "k.1.-2.csv": "64,-65,a,b\n"}
	for name, rows := range files {
		path := filepath.Join(s.out, filepath.Dir(stampFile), name)
		if err := os.WriteFile(path, []byte(rows), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w.do(func(db *leveldb.DB) error {
		return errors.Join(
			db.Put(subChunk(chunks.Overworld, 63*16+8, 63*16+8), []byte("gold"), nil),
			db.Put(subChunk(chunks.Overworld, 64*16+8, -65*16+8), []byte("gold"), nil),
		)
	})
	render()

	for name := range files {
		if left, err := os.ReadFile(filepath.Join(s.out, filepath.Dir(stampFile), name)); err != nil || len(left) != 0 {
			t.Errorf("%s still holds %q (%v)", name, left, err)
		}
	}
}

// What fails names a file, and a stamp file or a picture is named after where
// it is in the world.
func TestRender_LogsNoFilePaths(t *testing.T) {
	for name, block := range map[string]func(w journalWorld, s *stamps) string{
		"log": func(w journalWorld, _ *stamps) string { return filepath.Join(w.dir, "db", "999999.log") },
		"stamp file": func(_ journalWorld, s *stamps) string {
			return filepath.Join(s.out, stampFile)
		},
		"record": func(_ journalWorld, s *stamps) string { return filepath.Join(s.out, journalFile) },
	} {
		t.Run(name, func(t *testing.T) {
			w, s, _ := journalRender(t)
			var said bytes.Buffer
			s.u.Logger = slog.New(slog.NewTextHandler(&said, nil))
			w.put(subChunk(chunks.Overworld, -72, -40), "gold")
			// A directory where a file is expected fails whoever opens it.
			path := block(w, s)
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(path, "in the way"), 0o755); err != nil {
				t.Fatal(err)
			}
			// The stand-in renderer cannot write over a directory either,
			// so only what was said before it ran is looked at.
			_ = s.u.Render(context.Background(), w.dir, "overworld", s.out, 0)

			got := said.String()
			if !strings.Contains(got, "level=WARN") {
				t.Fatalf("nothing was warned of: %q", got)
			}
			if strings.Contains(got, w.dir) || strings.Contains(got, s.out) {
				t.Fatalf("a path was logged: %q", got)
			}
		})
	}
}

// writeLog writes a log of its own holding one value for each key.
func writeLog(t *testing.T, name string, key []byte, value string) {
	t.Helper()
	w := journalWorld{t, t.TempDir()}
	w.put(key, value)
	if err := os.WriteFile(name, snapshotLog(t, w), 0o644); err != nil {
		t.Fatal(err)
	}
}

func logName(t *testing.T, w journalWorld) string {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(w.dir, "db", "*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs %v: %v", logs, err)
	}
	return logs[0]
}

func snapshotLog(t *testing.T, w journalWorld) []byte {
	t.Helper()
	raw, err := os.ReadFile(logName(t, w))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func restoreLog(t *testing.T, w journalWorld, raw []byte) {
	t.Helper()
	if err := os.WriteFile(logName(t, w), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func digests(t *testing.T, db string) map[string]string {
	t.Helper()
	got, err := logDigests(db, "overworld")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestLogDigests_ReadsEveryLogInOrder(t *testing.T) {
	key, elsewhere := subChunk(chunks.Overworld, -72, -40), subChunk(chunks.Overworld, 40, 40)
	of := func(logs ...[]byte) map[string]string {
		t.Helper()
		db := t.TempDir()
		for i := 0; i < len(logs); i += 2 {
			writeLog(t, filepath.Join(db, fmt.Sprintf("%06d.log", i/2+1)), logs[i], string(logs[i+1]))
		}
		return digests(t, db)
	}
	old, new := []byte("old"), []byte("new")

	if got := of(key, old, elsewhere, new); len(got) != 2 {
		t.Fatalf("two logs gave %d tiles", len(got))
	}
	if !maps.Equal(of(key, old, key, new), of(key, new)) {
		t.Fatal("the later log did not win")
	}
}

func TestLogDigests_ARecordCutShortEndsTheLog(t *testing.T) {
	w := journalWorld{t, t.TempDir()}
	db := filepath.Join(w.dir, "db")
	// Long enough to span several of the log's blocks, as a batch of
	// sub-chunks does, and not so regular that it is compressed away.
	noise := make([]byte, 100<<10)
	_, _ = rand.Read(noise)
	w.do(func(d *leveldb.DB) error {
		return errors.Join(
			d.Put(subChunk(chunks.Overworld, -72, -40), []byte("whole"), nil),
			d.Put(subChunk(chunks.Overworld, 40, 40), noise, nil),
		)
	})
	raw := snapshotLog(t, w)
	restoreLog(t, w, raw[:len(raw)/2])

	if got := digests(t, db); len(got) != 1 {
		t.Fatalf("a log cut short gave %d tiles, want the one written whole", len(got))
	}
}

func TestRender_AFailedRenderLeavesTheEditToBeDrawn(t *testing.T) {
	w, s, render := journalRender(t)

	w.put(subChunk(chunks.Overworld, -72, -40), "gold")
	s.fail = true
	render()
	// The renderer may have stamped the tile before it failed.
	if err := os.WriteFile(filepath.Join(s.out, stampFile), []byte(drawnStamps), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fail = false
	if got, want := render(), withoutEdited; got != want {
		t.Fatalf("after a failed render the renderer found %q, want %q", got, want)
	}
}
