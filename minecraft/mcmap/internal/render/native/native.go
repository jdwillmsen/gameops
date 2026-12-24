// Package native draws the map's tiles from a world's database with this
// service's own block reader and colours, in the layout the rest of the
// service already serves.
package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/biomes"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/layers"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
)

const (
	format         = "png"
	propertiesFile = "native.map.json"
	// minZoom is the widest zoom drawn, 16,384 blocks to a tile. The page
	// scales tiles itself past what is drawn, but would have to fetch very
	// many of them if the pyramid stopped near zoom 0.
	minZoom = -6
	// tagSubChunk marks a chunk record that holds blocks.
	tagSubChunk = 0x2f
	// A tile at zoom 0 is this many chunks square, and a region this many.
	tileChunks   = layers.TileSize / 16
	regionChunks = 32
)

var dimensions = map[string]chunks.Dimension{
	"overworld": chunks.Overworld, "nether": chunks.Nether, "end": chunks.End,
}

// Renderer is a render.Renderer that needs no program but this one.
type Renderer struct {
	// WorkDir holds the links a world is read through, and has to be on the
	// world's filesystem for that to cost no copy.
	WorkDir string
	// Workers is how many tiles are drawn at once.
	Workers    int
	NetherTopY int
	Logger     *slog.Logger

	// The links are swept on each open, so one render at a time.
	mu sync.Mutex
}

// Version names this renderer's drawing in the days history keeps, and
// moves when the same world would be drawn differently.
const Version = "native-1"

var _ render.Renderer = (*Renderer)(nil)

// Prepare makes sure there is somewhere to open a world from.
func (r *Renderer) Prepare(context.Context) error {
	return os.MkdirAll(r.WorkDir, 0o755)
}

// Render draws one dimension of world into out. Every tile is drawn again
// each time.
func (r *Renderer) Render(ctx context.Context, world, dimension, out string, topY int) error {
	dim, ok := dimensions[dimension]
	if !ok {
		return fmt.Errorf("unknown dimension %q", dimension)
	}
	spec, err := r.spec(dim, topY)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	db, done, err := chunks.OpenView(filepath.Join(world, "db"), r.WorkDir)
	if err != nil {
		return err
	}
	defer done()
	present, err := columns(ctx, db, dim)
	if err != nil {
		return err
	}
	// A dimension nobody has been to has no map, which is not a failure.
	if len(present) == 0 {
		return removeMap(out)
	}
	painted, err := biomes.Scan(ctx, db, time.Now(), -1)
	if err != nil {
		return fmt.Errorf("reading biomes: %w", err)
	}

	wanted := map[image.Point]bool{}
	info := render.Info{MinZoom: minZoom, Format: format}
	first := true
	for pos := range present {
		wanted[image.Pt(floorDiv(int(pos.X), tileChunks), floorDiv(int(pos.Z), tileChunks))] = true
		x, z := floorDiv(int(pos.X), regionChunks), floorDiv(int(pos.Z), regionChunks)
		if first {
			info.MinRegionX, info.MaxRegionX, info.MinRegionZ, info.MaxRegionZ, first = x, x, z, z, false
			continue
		}
		info.MinRegionX, info.MaxRegionX = min(info.MinRegionX, x), max(info.MaxRegionX, x)
		info.MinRegionZ, info.MaxRegionZ = min(info.MinRegionZ, z), max(info.MaxRegionZ, z)
	}

	drawer := &layers.Renderer{
		Reader: layers.Reader{DB: db, Registry: layers.NewRegistry()},
		Biomes: func() layers.Biomes { return painted },
	}
	drawn, unreadable, err := r.draw(ctx, drawer, spec, wanted, out)
	if err != nil {
		return err
	}
	// Chunks with nothing drawn from any of them means a save this cannot
	// read, and the last good map is better than a blank one.
	if len(drawn) == 0 {
		return fmt.Errorf("%d chunks and no tile with anything on it; %d chunks could not be read", len(present), unreadable)
	}
	if unreadable > 0 {
		r.log().Warn("chunks with a part that could not be read", "dimension", dimension, "chunks", unreadable)
	}
	if err := prune(out, 0, drawn); err != nil {
		return err
	}
	for zoom := -1; zoom >= minZoom; zoom-- {
		if drawn, err = shrink(ctx, out, zoom, drawn); err != nil {
			return err
		}
		if err := prune(out, zoom, drawn); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	// Written last, so that its time says when a whole map was finished.
	return write(filepath.Join(out, propertiesFile), raw)
}

// spec is what is looked at: the whole height of a dimension, or the
// nether below the height it is cut at.
func (r *Renderer) spec(dim chunks.Dimension, topY int) (layers.Spec, error) {
	top := layers.MaxY(dim)
	if dim == chunks.Nether {
		if topY == 0 {
			topY = r.NetherTopY
		}
		top = topY
	} else if topY != 0 {
		return layers.Spec{}, fmt.Errorf("%s is not drawn as a cut", dim.Name())
	}
	spec := layers.Spec{Dim: dim, Cut: top, Thickness: top - layers.MinY(dim) + 1, Style: layers.Surface}
	return spec, spec.Valid()
}

// draw writes the zoom-0 tiles and returns those that have anything on
// them.
func (r *Renderer) draw(ctx context.Context, drawer *layers.Renderer, spec layers.Spec, wanted map[image.Point]bool, out string) (map[image.Point]bool, int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan image.Point)
	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		drawn      = map[image.Point]bool{}
		unreadable int
		failed     error
	)
	for range max(r.Workers, 1) {
		wg.Go(func() {
			for at := range jobs {
				data, timings, ok, err := drawer.Tile(spec, 0, at.X, at.Y)
				if err == nil && ok {
					err = write(tilePath(out, 0, at), data)
				}
				mu.Lock()
				unreadable += timings.Unreadable
				switch {
				case err != nil && failed == nil:
					failed = err
					cancel()
				case err == nil && ok:
					drawn[at] = true
				}
				mu.Unlock()
			}
		})
	}
	// In order, so that neighbouring tiles find the database's blocks warm.
	order := slices.SortedFunc(maps.Keys(wanted), func(a, b image.Point) int {
		if a.X != b.X {
			return a.X - b.X
		}
		return a.Y - b.Y
	})
send:
	for _, at := range order {
		select {
		case jobs <- at:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if failed != nil {
		return nil, unreadable, failed
	}
	return drawn, unreadable, ctx.Err()
}

// shrink draws the tiles of zoom from the four each covers one zoom in.
func shrink(ctx context.Context, out string, zoom int, children map[image.Point]bool) (map[image.Point]bool, error) {
	parents := map[image.Point]bool{}
	for at := range children {
		parents[image.Pt(floorDiv(at.X, 2), floorDiv(at.Y, 2))] = true
	}
	const half = layers.TileSize / 2
	full := image.NewNRGBA(image.Rect(0, 0, layers.TileSize*2, layers.TileSize*2))
	small := image.NewNRGBA(image.Rect(0, 0, layers.TileSize, layers.TileSize))
	for at := range parents {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clear(full.Pix)
		for dy := range 2 {
			for dx := range 2 {
				child := image.Pt(at.X*2+dx, at.Y*2+dy)
				if !children[child] {
					continue
				}
				img, err := read(tilePath(out, zoom+1, child))
				if err != nil {
					return nil, err
				}
				to := image.Rect(dx*half*2, dy*half*2, dx*half*2+layers.TileSize, dy*half*2+layers.TileSize)
				draw.Draw(full, to, img, image.Point{}, draw.Src)
			}
		}
		halve(full, small)
		var data bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&data, small); err != nil {
			return nil, err
		}
		if err := write(tilePath(out, zoom, at), data.Bytes()); err != nil {
			return nil, err
		}
	}
	return parents, nil
}

// halve averages each square of four pixels of from into one of to. Colour
// is weighted by opacity, so that ground at the edge of the world does not
// darken towards the nothing beside it.
func halve(from, to *image.NRGBA) {
	for y := range to.Rect.Dy() {
		for x := range to.Rect.Dx() {
			var r, g, b, a int
			for _, o := range [4]int{0, 4, from.Stride, from.Stride + 4} {
				p := from.Pix[y*2*from.Stride+x*8+o:][:4]
				w := int(p[3])
				r, g, b, a = r+int(p[0])*w, g+int(p[1])*w, b+int(p[2])*w, a+w
			}
			out := to.Pix[y*to.Stride+x*4:][:4]
			if a == 0 {
				out[0], out[1], out[2], out[3] = 0, 0, 0, 0
				continue
			}
			out[0], out[1], out[2], out[3] = uint8(r/a), uint8(g/a), uint8(b/a), uint8(a/4)
		}
	}
}

// columns is every chunk of a dimension that holds blocks.
func columns(ctx context.Context, db *leveldb.DB, dim chunks.Dimension) (map[chunks.Pos]bool, error) {
	out := map[chunks.Pos]bool{}
	it := db.NewIterator(nil, nil)
	defer it.Release()
	for n := 0; it.Next(); n++ {
		if n%65536 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pos, tag, ok := chunks.RecordOf(it.Key())
		if ok && tag == tagSubChunk && pos.Dim == dim {
			out[pos] = true
		}
	}
	return out, it.Error()
}

// Info describes what a completed Render left in out.
func (r *Renderer) Info(out string) (render.Info, error) {
	raw, err := os.ReadFile(filepath.Join(out, propertiesFile))
	if err != nil {
		return render.Info{}, err
	}
	var info render.Info
	if err := json.Unmarshal(raw, &info); err != nil || info.Format != format {
		return render.Info{}, fmt.Errorf("%s does not describe a map", propertiesFile)
	}
	return info, nil
}

// RenderedAt reports when out last finished rendering.
func (r *Renderer) RenderedAt(out string) (time.Time, bool) {
	info, err := os.Stat(filepath.Join(out, propertiesFile))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// TilePath is where the tile at (zoom, x, y) lives under out.
func (r *Renderer) TilePath(out, format string, zoom, x, y int) string {
	return render.TilePath(out, format, zoom, x, y)
}

// Tiles is every tile under out.
func (r *Renderer) Tiles(out, format string, yield func(render.Tile, string) error) error {
	return render.Tiles(out, format, yield)
}

func (r *Renderer) log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

func tilePath(out string, zoom int, at image.Point) string {
	return render.TilePath(out, format, zoom, at.X, at.Y)
}

// removeMap takes away a map of a dimension that no longer has any chunk.
func removeMap(out string) error {
	if err := os.Remove(filepath.Join(out, propertiesFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(out, "tiles"))
}

// prune removes the tiles of a zoom that the render did not draw.
func prune(out string, zoom int, keep map[image.Point]bool) error {
	return render.Tiles(out, format, func(t render.Tile, path string) error {
		if t.Zoom != zoom || keep[image.Pt(t.X, t.Y)] {
			return nil
		}
		return os.Remove(path)
	})
}

// write puts a file in place whole, since it may be being served.
func write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func read(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return png.Decode(f)
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
