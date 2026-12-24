package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/util"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers/layerstest"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
)

type made struct {
	pos    chunks.Pos
	top    int
	blocks func(x, y, z int) string
}

func ground(top int, block string) func(x, y, z int) string {
	return func(_, y, _ int) string {
		if y <= top {
			return block
		}
		return "air"
	}
}

func flat(d chunks.Dimension, x, z int32, top int, block string) made {
	return made{pos: chunks.Pos{Dim: d, X: x, Z: z}, top: top, blocks: ground(top, block)}
}

// world writes a world directory holding the chunks and nothing else.
func world(t *testing.T, chunksMade ...made) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "world")
	db, err := leveldb.OpenFile(filepath.Join(dir, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range chunksMade {
		if err := layerstest.Chunk(db, m.pos, m.top, m.blocks); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newRenderer(t *testing.T) *Renderer {
	t.Helper()
	r := &Renderer{WorkDir: filepath.Join(t.TempDir(), "work"), Workers: 2, NetherTopY: 100}
	if err := r.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func pixel(t *testing.T, r *Renderer, out string, zoom, x, y, px, py int) color.NRGBA {
	t.Helper()
	img, err := read(r.TilePath(out, format, zoom, x, y))
	if err != nil {
		t.Fatal(err)
	}
	return color.NRGBAModel.Convert(img.At(px, py)).(color.NRGBA)
}

func TestRender_DrawsTheMapAndEveryZoomOfIt(t *testing.T) {
	w := world(t,
		flat(chunks.Overworld, 0, 0, 64, "stone"),
		flat(chunks.Overworld, -1, -1, 64, "sand"),
		// Far enough to be another region.
		flat(chunks.Overworld, 40, 0, -20, "stone"),
	)
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}

	info, err := r.Info(out)
	if err != nil {
		t.Fatal(err)
	}
	want := render.Info{MinZoom: -6, MaxZoom: 0, MinRegionX: -1, MinRegionZ: -1, MaxRegionX: 1, MaxRegionZ: 0, Format: "png"}
	if info != want {
		t.Errorf("info = %+v, want %+v", info, want)
	}
	if _, ok := r.RenderedAt(out); !ok {
		t.Error("no time for a finished render")
	}

	// Ground far below the top of the world is as bright as its block: a
	// map from above has no cut to be deep under.
	stone := color.NRGBA{0x7d, 0x7d, 0x7d, 255}
	if got := pixel(t, r, out, 0, 0, 0, 8, 8); got != stone {
		t.Errorf("stone at y 64 = %v, want %v", got, stone)
	}
	if got := pixel(t, r, out, 0, 2, 0, 136, 8); got != stone {
		t.Errorf("stone at y -20 = %v, want %v", got, stone)
	}
	if got := pixel(t, r, out, 0, -1, -1, 248, 248); got.R < 200 || got.A != 255 {
		t.Errorf("sand west of the origin = %v", got)
	}
	if got := pixel(t, r, out, 0, 0, 0, 100, 100); got.A != 0 {
		t.Errorf("ground nobody made = %v, want clear", got)
	}
	// One zoom out the chunk is half the size, at the same place.
	if got := pixel(t, r, out, -1, 0, 0, 4, 4); got != stone {
		t.Errorf("stone at zoom -1 = %v, want %v", got, stone)
	}
	if got := pixel(t, r, out, -1, 0, 0, 12, 4); got.A != 0 {
		t.Errorf("beside it at zoom -1 = %v, want clear", got)
	}

	var zooms []int
	if err := r.Tiles(out, format, func(tile render.Tile, _ string) error {
		zooms = append(zooms, tile.Zoom)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	count := map[int]int{}
	for _, z := range zooms {
		count[z]++
	}
	// Three tiles of blocks; the two east of the origin share a parent from
	// zoom -2 on.
	if count[0] != 3 || count[-1] != 3 || count[-6] != 2 {
		t.Errorf("tiles by zoom = %v", count)
	}
}

func TestRender_DropsTheTilesOfGroundThatIsGone(t *testing.T) {
	r, out := newRenderer(t), t.TempDir()
	both := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone"))
	one := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	for _, w := range []string{both, one} {
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, zoom := range []int{0, -1, -2} {
		n := 100 >> (4 - zoom)
		if _, err := os.Stat(r.TilePath(out, format, zoom, n, n)); !os.IsNotExist(err) {
			t.Errorf("zoom %d tile %d still there: %v", zoom, n, err)
		}
	}
	if err := r.Render(context.Background(), world(t), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Info(out); err == nil {
		t.Error("a dimension with no chunk still describes a map")
	}
}

func TestRender_CutsTheNetherAtTheHeightAsked(t *testing.T) {
	column := func(_, y, _ int) string {
		switch {
		case y <= 30:
			return "soul_sand"
		case y >= 80 && y <= 120:
			return "netherrack"
		}
		return "air"
	}
	w := world(t, made{pos: chunks.Pos{Dim: chunks.Nether}, top: 120, blocks: column})
	r := newRenderer(t)
	seen := map[int]color.NRGBA{}
	for _, top := range []int{0, 60} {
		out := t.TempDir()
		if err := r.Render(context.Background(), w, "nether", out, top); err != nil {
			t.Fatal(err)
		}
		seen[top] = pixel(t, r, out, 0, 0, 0, 8, 8)
	}
	if seen[0] == seen[60] || seen[0].A == 0 || seen[60].A == 0 {
		t.Errorf("default cut %v and cut at 60 %v, want two different grounds", seen[0], seen[60])
	}
}

func TestRender_RefusesWhatItCannotDraw(t *testing.T) {
	r := newRenderer(t)
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	for name, call := range map[string]func(out string) error{
		"an overworld cut":  func(out string) error { return r.Render(context.Background(), w, "overworld", out, 60) },
		"no such dimension": func(out string) error { return r.Render(context.Background(), w, "aether", out, 0) },
		"nothing but air": func(out string) error {
			return r.Render(context.Background(), world(t, flat(chunks.Overworld, 0, 0, 64, "air")), "overworld", out, 0)
		},
		"a cancelled context": func(out string) error {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return r.Render(ctx, w, "overworld", out, 0)
		},
	} {
		out := t.TempDir()
		if err := call(out); err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, ok := r.RenderedAt(out); ok {
			t.Errorf("%s: reported as rendered", name)
		}
	}
}

func TestHalve_DoesNotDarkenTowardsNothing(t *testing.T) {
	from := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	from.SetNRGBA(0, 0, color.NRGBA{200, 100, 50, 255})
	to := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	halve(from, to)
	if got, want := to.NRGBAAt(0, 0), (color.NRGBA{200, 100, 50, 63}); got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

// One reading of the database serves every dimension and level drawn from
// the same snapshot, and a snapshot that has changed is read again.
func TestRender_ReadsASnapshotOnce(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Nether, 0, 0, 64, "netherrack"))
	r, out := newRenderer(t), t.TempDir()
	draw := func(dimension, out string) *worldScan {
		t.Helper()
		if err := r.Render(context.Background(), w, dimension, out, 0); err != nil {
			t.Fatal(err)
		}
		return r.last
	}
	first := draw("overworld", out)
	if draw("nether", t.TempDir()) != first {
		t.Error("the same snapshot was read twice")
	}

	db, err := leveldb.OpenFile(filepath.Join(w, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := flat(chunks.Overworld, 100, 100, 64, "stone")
	if err := layerstest.Chunk(db, m.pos, m.top, m.blocks); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if draw("overworld", out) == first {
		t.Error("a changed world was not read again")
	}
	if got := pixel(t, r, out, 0, 6, 6, 72, 72); got.A == 0 {
		t.Error("the new ground is not on the map")
	}
}

// damage writes over a chunk's lowest slice with something no reader of
// this format can make sense of, and drops its other slices.
func damage(t *testing.T, dir string, pos chunks.Pos) {
	t.Helper()
	db, err := leveldb.OpenFile(filepath.Join(dir, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prefix := chunks.RecordKey(pos, tagSubChunk)
	it := db.NewIterator(util.BytesPrefix(prefix), nil)
	defer it.Release()
	for it.Next() {
		if err := db.Put(bytes.Clone(it.Key()), []byte{0xff, 0xff, 0xff}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRender_KeepsTheTileOfGroundItCanNoLongerRead(t *testing.T) {
	far := chunks.Pos{Dim: chunks.Overworld, X: 100, Z: 100}
	chunksMade := []made{flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, far.X, far.Z, 64, "stone")}
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), world(t, chunksMade...), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	was := pixel(t, r, out, 0, 6, 6, 72, 72)

	damaged := world(t, chunksMade...)
	damage(t, damaged, far)
	if err := r.Render(context.Background(), damaged, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if got := pixel(t, r, out, 0, 6, 6, 72, 72); got != was {
		t.Errorf("tile of the damaged chunk = %v, want the last good %v", got, was)
	}
	if got := pixel(t, r, out, -1, 3, 3, 36, 36); got != was {
		t.Errorf("one zoom out = %v, want %v", got, was)
	}
	raw, err := os.ReadFile(filepath.Join(out, propertiesFile))
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ UnreadableChunks, KeptTiles int }
	if err := json.Unmarshal(raw, &result); err != nil || result.UnreadableChunks != 1 || result.KeptTiles != 1 {
		t.Errorf("result = %+v, %v; want one unreadable chunk and one kept tile", result, err)
	}
}

// Old tiles must not make a save that reads as nothing look like a render.
func TestRender_FailsWhenNothingCanBeReadThoughTilesAreThere(t *testing.T) {
	r, out := newRenderer(t), t.TempDir()
	m := flat(chunks.Overworld, 0, 0, 64, "stone")
	if err := r.Render(context.Background(), world(t, m), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	before, _ := r.RenderedAt(out)
	damaged := world(t, m)
	damage(t, damaged, m.pos)
	if err := r.Render(context.Background(), damaged, "overworld", out, 0); err == nil {
		t.Error("no error")
	}
	if after, _ := r.RenderedAt(out); !after.Equal(before) {
		t.Error("reported as rendered again")
	}
	if got := pixel(t, r, out, 0, 0, 0, 8, 8); got.A == 0 {
		t.Error("the last good tile was lost")
	}
}

// rewrite puts chunks over those of a world, as the game does when they
// change; the chunks not named keep their bytes.
func rewrite(t *testing.T, dir string, chunksMade ...made) {
	t.Helper()
	db, err := leveldb.OpenFile(filepath.Join(dir, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, m := range chunksMade {
		if err := layerstest.Chunk(db, m.pos, m.top, m.blocks); err != nil {
			t.Fatal(err)
		}
	}
}

// files is every tile under out as the file it is now: a redrawn tile is a
// new file put in the old one's place.
func files(t *testing.T, r *Renderer, out string) map[render.Tile]os.FileInfo {
	t.Helper()
	got := map[render.Tile]os.FileInfo{}
	if err := r.Tiles(out, format, func(tile render.Tile, path string) error {
		info, err := os.Stat(path)
		got[tile] = info
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// written is the tiles that are not the files they were.
func written(t *testing.T, r *Renderer, out string, were map[render.Tile]os.FileInfo) map[render.Tile]bool {
	t.Helper()
	got := map[render.Tile]bool{}
	for tile, info := range files(t, r, out) {
		if !os.SameFile(were[tile], info) {
			got[tile] = true
		}
	}
	return got
}

var longAgo = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func TestRender_RedrawsOnlyWhatChanged(t *testing.T) {
	// Chunk 15 is the eastern edge of the first tile and chunk 16 the
	// western edge of the second, which is lit by it; 100 is far from both.
	before := []made{
		flat(chunks.Overworld, 15, 0, 64, "stone"),
		flat(chunks.Overworld, 16, 0, 64, "stone"),
		flat(chunks.Overworld, 100, 100, 64, "stone"),
	}
	r, out := newRenderer(t), t.TempDir()
	render1 := func(w string) {
		t.Helper()
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
	}
	w := world(t, before...)
	render1(w)
	lit := pixel(t, r, out, 0, 1, 0, 0, 8)

	were := files(t, r, out)
	render1(w)
	if got := written(t, r, out, were); len(got) != 0 {
		t.Errorf("an unchanged world rewrote %v", got)
	}

	rewrite(t, w, flat(chunks.Overworld, 15, 0, 70, "sand"))
	render1(w)
	got := written(t, r, out, were)
	for _, tile := range []render.Tile{{Zoom: 0}, {Zoom: 0, X: 1}, {Zoom: -1}, {Zoom: -6}} {
		if !got[tile] {
			t.Errorf("%+v was not redrawn", tile)
		}
	}
	for _, tile := range []render.Tile{{Zoom: 0, X: 6, Y: 6}, {Zoom: -1, X: 3, Y: 3}} {
		if got[tile] {
			t.Errorf("%+v was redrawn for a change far from it", tile)
		}
	}
	if now := pixel(t, r, out, 0, 1, 0, 0, 8); now == lit {
		t.Errorf("the edge is lit as before, %v", now)
	}
}

func TestRender_DrawsAgainATileThatHasGone(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	for _, gone := range []int{0, -3} {
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(r.TilePath(out, format, gone, 0, 0)); err != nil {
			t.Fatal(err)
		}
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(r.TilePath(out, format, gone, 0, 0)); err != nil {
			t.Errorf("zoom %d: %v", gone, err)
		}
	}
}

func TestRender_DropsAKeptTileThatDoesNotDecode(t *testing.T) {
	chunksMade := []made{flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone")}
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), world(t, chunksMade...), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(r.TilePath(out, format, 0, 6, 6), 0); err != nil {
		t.Fatal(err)
	}
	damaged := world(t, chunksMade...)
	damage(t, damaged, chunks.Pos{Dim: chunks.Overworld, X: 100, Z: 100})
	if err := r.Render(context.Background(), damaged, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.TilePath(out, format, 0, 6, 6)); !os.IsNotExist(err) {
		t.Errorf("the empty file is still there: %v", err)
	}
}

// Damage next door is no reason to keep a picture of ground that is gone:
// the tile reads the chunks to its north and west only to light its edge.
func TestRender_DoesNotKeepATileForDamageBesideIt(t *testing.T) {
	west, far := flat(chunks.Overworld, 15, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone")
	r, out := newRenderer(t), t.TempDir()
	before := world(t, west, flat(chunks.Overworld, 16, 0, 64, "stone"), far)
	if err := r.Render(context.Background(), before, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	after := world(t, west, flat(chunks.Overworld, 16, 0, 64, "air"), far)
	damage(t, after, west.pos)
	if err := r.Render(context.Background(), after, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.TilePath(out, format, 0, 1, 0)); !os.IsNotExist(err) {
		t.Errorf("the tile of ground now empty was kept: %v", err)
	}
	if _, err := os.Stat(r.TilePath(out, format, 0, 0, 0)); err != nil {
		t.Errorf("the damaged chunk's own tile was not: %v", err)
	}
}

// A decoder that panics on some record must cost a render, not the process.
func TestDraw_TurnsAPanicIntoAnError(t *testing.T) {
	r := newRenderer(t)
	spec, err := r.spec(chunks.Overworld, 0)
	if err != nil {
		t.Fatal(err)
	}
	drawer := &layers.Renderer{Biomes: func() layers.Biomes { panic("boom") }}
	_, err = r.draw(context.Background(), drawer, spec, map[image.Point]bool{{}: true}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

// A tile that cannot be opened just now may well be a good picture: that is
// a failed render, not grounds to take the ground off the map.
func TestRender_FailsRatherThanDropATileItCannotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file of any mode")
	}
	chunksMade := []made{flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone")}
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), world(t, chunksMade...), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	old := r.TilePath(out, format, 0, 6, 6)
	if err := os.Chmod(old, 0); err != nil {
		t.Fatal(err)
	}
	damaged := world(t, chunksMade...)
	damage(t, damaged, chunks.Pos{Dim: chunks.Overworld, X: 100, Z: 100})
	if err := r.Render(context.Background(), damaged, "overworld", out, 0); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v, want the refusal to open the tile", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("the tile was pruned: %v", err)
	}
}

func TestRender_DropsAKeptTileThatWasCutShort(t *testing.T) {
	chunksMade := []made{flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone")}
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), world(t, chunksMade...), "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	old := r.TilePath(out, format, 0, 6, 6)
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(old, info.Size()/2); err != nil {
		t.Fatal(err)
	}
	damaged := world(t, chunksMade...)
	damage(t, damaged, chunks.Pos{Dim: chunks.Overworld, X: 100, Z: 100})
	if err := r.Render(context.Background(), damaged, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("half a picture is still there: %v", err)
	}
}

// Two snapshots must not share a stamp for want of either: the names and
// sizes of a database's files are alike from one world to another, and a
// file can be rewritten at the size it was.
func TestStampOf_NamesTheDirectoryAndTheFilesTimes(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	make1 := func() string {
		dir := t.TempDir()
		path := filepath.Join(dir, "000001.ldb")
		if err := os.WriteFile(path, []byte("same"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	stamp := func(dir string) string {
		t.Helper()
		s, err := stampOf(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	one, other := make1(), make1()
	first := stamp(one)
	if stamp(one) != first {
		t.Error("the same files were stamped differently")
	}
	if stamp(other) == first {
		t.Error("another directory of like files has the same stamp")
	}
	later := at.Add(time.Second)
	if err := os.Chtimes(filepath.Join(one, "000001.ldb"), later, later); err != nil {
		t.Fatal(err)
	}
	if stamp(one) == first {
		t.Error("a file rewritten at the same size has the same stamp")
	}
}

func TestRender_HoldsOnlyWhatItDrawsWithAndNothingAfterAFailure(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	if r.last == nil {
		t.Fatal("nothing held for the next map of the snapshot")
	}
	if r.last.biomes.Heights() != nil {
		t.Error("surface heights are held and nothing here uses them")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Render(ctx, w, "overworld", t.TempDir(), 0); err == nil {
		t.Fatal("a cancelled render succeeded")
	}
	if r.last != nil {
		t.Error("the reading is still held after a cancelled render")
	}
}

// A tile is reused only if it is a whole picture, and one that cannot be
// opened to see is a failed render and not a tile to drop.
func TestRender_ReusesOnlyWholeTiles(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	again := func() error { return r.Render(context.Background(), w, "overworld", out, 0) }
	if err := again(); err != nil {
		t.Fatal(err)
	}
	for _, zoom := range []int{0, -3} {
		path := r.TilePath(out, format, zoom, 0, 0)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, info.Size()/2); err != nil {
			t.Fatal(err)
		}
		if err := again(); err != nil {
			t.Fatal(err)
		}
		if _, err := read(path); err != nil {
			t.Errorf("zoom %d was not drawn again: %v", zoom, err)
		}
	}
	if os.Geteuid() == 0 {
		return
	}
	path := r.TilePath(out, format, 0, 0, 0)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := again(); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v, want the refusal to open the tile", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the tile was pruned: %v", err)
	}
}

// pictures is every tile under out by its bytes.
func pictures(t *testing.T, r *Renderer, out string) map[render.Tile]string {
	t.Helper()
	got := map[render.Tile]string{}
	if err := r.Tiles(out, format, func(tile render.Tile, path string) error {
		raw, err := os.ReadFile(path)
		got[tile] = string(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// asFull compares what is under out with a first render of the same world.
func asFull(t *testing.T, w, out string) {
	t.Helper()
	asFullOf(t, w, out, "overworld", 0)
}

func asFullOf(t *testing.T, w, out, dimension string, topY int) {
	t.Helper()
	r, full := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, dimension, full, topY); err != nil {
		t.Fatal(err)
	}
	got, want := pictures(t, r, out), pictures(t, r, full)
	for tile, picture := range want {
		if got[tile] != picture {
			t.Errorf("%+v differs from a full render", tile)
		}
	}
	for tile := range got {
		if _, ok := want[tile]; !ok {
			t.Errorf("%+v is left over from an earlier render", tile)
		}
	}
}

func remove(t *testing.T, dir string, pos chunks.Pos) {
	t.Helper()
	db, err := leveldb.OpenFile(filepath.Join(dir, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	it := db.NewIterator(util.BytesPrefix(chunks.RecordKey(pos, tagSubChunk)), nil)
	defer it.Release()
	for it.Next() {
		if err := db.Delete(bytes.Clone(it.Key()), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// inBiome stores one biome for the whole of a chunk.
func inBiome(t *testing.T, dir string, pos chunks.Pos, id uint32) {
	t.Helper()
	db, err := leveldb.OpenFile(filepath.Join(dir, "db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A heightmap, then one storage that is all one palette entry.
	record := binary.LittleEndian.AppendUint32(append(make([]byte, 512), 1), id)
	if err := db.Put(chunks.RecordKey(pos, biomes.TagData3D), record, nil); err != nil {
		t.Fatal(err)
	}
}

// Each edit is one a tile could miss: across a border that only lights it,
// of biomes and no block, or of ground that goes away.
func TestRender_AChangedOnlyRenderMatchesAFullOne(t *testing.T) {
	at := func(x, z int32) chunks.Pos { return chunks.Pos{Dim: chunks.Overworld, X: x, Z: z} }
	grass := func(x, z int32, top int) made { return flat(chunks.Overworld, x, z, top, "grass_block") }
	w := world(t, grass(5, 15, 64), grass(5, 16, 64), grass(15, 40, 64), grass(16, 40, 64), grass(100, 100, 64))
	const plains, desert = 1, 2
	inBiome(t, w, at(100, 100), plains)
	r, out := newRenderer(t), t.TempDir()
	for _, step := range []struct {
		name string
		edit func()
	}{
		{"the first render", func() {}},
		{"a change in the last row north of a tile", func() { rewrite(t, w, grass(5, 15, 70)) }},
		{"a change in the last column west of a tile", func() { rewrite(t, w, grass(15, 40, 70)) }},
		{"a change of biome and nothing else", func() { inBiome(t, w, at(100, 100), desert) }},
		{"ground that goes", func() { remove(t, w, at(100, 100)) }},
	} {
		step.edit()
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if asFull(t, w, out); t.Failed() {
			t.Fatalf("after %s", step.name)
		}
	}
}

func TestRender_DrawsAgainWhenTheCutMoves(t *testing.T) {
	column := func(_, y, _ int) string {
		switch {
		case y <= 30:
			return "soul_sand"
		case y >= 80 && y <= 120:
			return "netherrack"
		}
		return "air"
	}
	w := world(t, made{pos: chunks.Pos{Dim: chunks.Nether}, top: 120, blocks: column})
	r, out := newRenderer(t), t.TempDir()
	for _, top := range []int{100, 60} {
		if err := r.Render(context.Background(), w, "nether", out, top); err != nil {
			t.Fatal(err)
		}
	}
	asFullOf(t, w, out, "nether", 60)
}

// A render that stops part way leaves tiles that are no longer what the
// last record says, so it must leave no record.
func TestRender_AFailedRenderLeavesNoRecord(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Render(ctx, w, "overworld", out, 0); err == nil {
		t.Fatal("a cancelled render succeeded")
	}
	if _, err := os.Stat(filepath.Join(out, stateFile)); !os.IsNotExist(err) {
		t.Errorf("the record is still there: %v", err)
	}
}

func TestRender_GoesOnCountingGroundItCannotRead(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 1, 0, 64, "stone"))
	damage(t, w, chunks.Pos{Dim: chunks.Overworld, X: 1})
	r, out := newRenderer(t), t.TempDir()
	for range 2 {
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(out, propertiesFile))
		if err != nil {
			t.Fatal(err)
		}
		var said result
		if err := json.Unmarshal(raw, &said); err != nil || said.UnreadableChunks != 1 {
			t.Errorf("result = %+v, %v; want one unreadable chunk", said, err)
		}
	}
}

// With no record there is no knowing which zooms are behind, and a tile
// kept over unreadable ground is not one that gets drawn again.
func TestRender_RebuildsEveryZoomWithNoRecord(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	again := func() {
		t.Helper()
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
	}
	again()
	parent := r.TilePath(out, format, -1, 3, 3)
	want, err := os.ReadFile(parent)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(r.TilePath(out, format, -1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	damage(t, w, chunks.Pos{Dim: chunks.Overworld, X: 100, Z: 100})
	if err := errors.Join(write(parent, other), os.Remove(filepath.Join(out, stateFile))); err != nil {
		t.Fatal(err)
	}
	again()
	if got, err := os.ReadFile(parent); err != nil || !bytes.Equal(got, want) {
		t.Errorf("the zoom over the kept tile was not rebuilt: %v", err)
	}
}

// A zoomed-out tile left with nothing under it is taken away, and what it
// was part of has to be put together again without it.
func TestRender_RebuildsAboveAZoomedOutTileItRemoves(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 32, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	// As a render stopped between two zooms leaves it: the tile gone, the
	// one over it not.
	if err := os.Remove(r.TilePath(out, format, 0, 2, 0)); err != nil {
		t.Fatal(err)
	}
	remove(t, w, chunks.Pos{Dim: chunks.Overworld, X: 32})
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	asFull(t, w, out)
}

func TestRender_ReplacesAZoomedOutTileItCannotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file of any mode")
	}
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"))
	r, out := newRenderer(t), t.TempDir()
	again := func() {
		t.Helper()
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
		asFull(t, w, out)
	}
	again()
	for _, edit := range []func(){
		func() {},
		func() { rewrite(t, w, flat(chunks.Overworld, 0, 0, 70, "sand")) },
		func() {
			if err := os.Remove(filepath.Join(out, stateFile)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		if err := os.Chmod(r.TilePath(out, format, -1, 0, 0), 0); err != nil {
			t.Fatal(err)
		}
		edit()
		again()
	}
}

// Another build of the service redraws the tiles and leaves the record as
// it was; going back to this one must not take the record's word.
func TestRender_DrawsAgainATileThatSomethingElseDrew(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "sand"))
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile(r.TilePath(out, format, 0, 6, 6))
	if err != nil {
		t.Fatal(err)
	}
	mine := r.TilePath(out, format, 0, 0, 0)
	if err := errors.Join(write(mine, theirs), os.Chtimes(mine, longAgo, longAgo)); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	asFull(t, w, out)
}

// A tile drawn over ground that would not read is not remembered; when it
// goes, the zooms above it still have to lose it.
func TestRender_DropsATileItDidNotRememberFromTheZoomsAbove(t *testing.T) {
	gone := []chunks.Pos{{Dim: chunks.Overworld}, {Dim: chunks.Overworld, X: 1}}
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 1, 0, 64, "stone"),
		flat(chunks.Overworld, 20, 0, 64, "stone"))
	damage(t, w, gone[1])
	r, out := newRenderer(t), t.TempDir()
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	for _, pos := range gone {
		remove(t, w, pos)
	}
	if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
		t.Fatal(err)
	}
	asFull(t, w, out)
}

func TestRender_DrawsEverythingWhenTheRecordCannotBeUsed(t *testing.T) {
	w := world(t, flat(chunks.Overworld, 0, 0, 64, "stone"), flat(chunks.Overworld, 100, 100, 64, "stone"))
	for name, spoil := range map[string]func(path string) error{
		"missing": os.Remove,
		"damaged": func(path string) error { return os.WriteFile(path, []byte(`{"build":`), 0o644) },
		"of another build": func(path string) error {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var state drawnState
			if err := json.Unmarshal(raw, &state); err != nil {
				return err
			}
			state.Build = "an earlier one"
			if raw, err = json.Marshal(state); err != nil {
				return err
			}
			return os.WriteFile(path, raw, 0o644)
		},
	} {
		r, out := newRenderer(t), t.TempDir()
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatal(err)
		}
		were := files(t, r, out)
		if err := spoil(filepath.Join(out, stateFile)); err != nil {
			t.Fatal(err)
		}
		if err := r.Render(context.Background(), w, "overworld", out, 0); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, all := len(written(t, r, out, were)), len(pictures(t, r, out)); got != all {
			t.Errorf("record %s: %d of %d tiles drawn again", name, got, all)
		}
	}
}
