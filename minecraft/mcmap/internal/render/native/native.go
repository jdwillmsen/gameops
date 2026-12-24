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
	"runtime/debug"
	"slices"
	"sync"
	"time"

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

	// The links are swept on each open, so one render at a time. The same
	// lock guards what was read last.
	mu    sync.Mutex
	last  *worldScan
	build string
}

// Version names this renderer's drawing in the days history keeps, and
// moves when the same world would be drawn differently.
const Version = "native-1"

var _ render.Renderer = (*Renderer)(nil)

// Prepare makes sure there is somewhere to open a world from.
func (r *Renderer) Prepare(context.Context) error {
	return os.MkdirAll(r.WorkDir, 0o755)
}

// Render draws one dimension of world into out. A tile is drawn again only
// if a chunk it shows has changed since it was.
func (r *Renderer) Render(ctx context.Context, world, dimension, out string, topY int) (err error) {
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
	// The reading is as large as the world and is only worth holding for the
	// next map of the same snapshot, which a failed render does not promise.
	defer func() {
		if err != nil {
			r.last = nil
		}
	}()

	stamp, err := stampOf(filepath.Join(world, "db"))
	if err != nil {
		return err
	}
	db, done, err := chunks.OpenView(filepath.Join(world, "db"), r.WorkDir)
	if err != nil {
		return err
	}
	defer done()
	seen, err := r.scan(ctx, db, stamp)
	if err != nil {
		return err
	}
	present := seen.present[dim]
	// A dimension nobody has been to has no map, which is not a failure.
	if len(present) == 0 {
		return removeMap(out)
	}

	wanted := map[image.Point]bool{}
	info := render.Info{MinZoom: minZoom, Format: format}
	first := true
	for pos := range present {
		wanted[tileOf(pos)] = true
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
		Biomes: func() layers.Biomes { return seen.biomes },
	}
	before := r.lastDrawn(out)
	// Until this render is whole, nothing on disk can be taken as drawn: a
	// zoom left half done would otherwise never be finished.
	if err := forget(out); err != nil {
		return err
	}
	now := drawnState{Build: before.Build, Tiles: map[string]tileState{}}
	stale := map[image.Point]bool{}
	unchanged := map[image.Point]bool{}
	for at := range wanted {
		sig := seen.signature(spec, at)
		was, ok := before.Tiles[key(at)]
		var there bool
		var since int64
		if ok && was.Signature == sig {
			if since, there, err = whole(tilePath(out, 0, at)); err != nil {
				return err
			}
		}
		// A file written since is another render's, which leaves this
		// record behind it: an older build does, after a rollback.
		if ok && was.Signature == sig && was.Drawn == there && was.Written == since {
			now.Tiles[key(at)] = was
			if was.Drawn {
				unchanged[at] = true
			}
			continue
		}
		stale[at] = true
		now.Tiles[key(at)] = tileState{Signature: sig}
	}
	sum, err := r.draw(ctx, drawer, spec, stale, out)
	if err != nil {
		return err
	}
	// Chunks with nothing drawn from any of them means a save this cannot
	// read, and the last good map is better than a blank one.
	if len(sum.drawn)+len(unchanged) == 0 {
		return fmt.Errorf("%d chunks and no tile with anything on it; %d chunks could not be read", len(present), len(sum.damaged))
	}
	if len(sum.damaged) > 0 {
		r.log().Warn("chunks with a part that could not be read",
			"dimension", dimension, "chunks", len(sum.damaged), "tiles kept", len(sum.kept))
	}
	for at := range stale {
		state := now.Tiles[key(at)]
		if state.Drawn = sum.drawn[at]; state.Drawn {
			info, err := os.Stat(tilePath(out, 0, at))
			if err != nil {
				return err
			}
			state.Written = info.ModTime().UnixNano()
		}
		now.Tiles[key(at)] = state
	}
	// A tile with ground that would not read is looked at again next time,
	// so that it is counted again and drawn once it can be.
	for at := range sum.damagedTiles {
		delete(now.Tiles, key(at))
	}
	all := maps.Clone(unchanged)
	maps.Copy(all, sum.drawn)
	maps.Copy(all, sum.kept)
	// What has to be put together again one zoom out: what was drawn, and
	// what was taken away. The second is told from the disk, since a tile
	// need not be in the record to be there.
	changed := maps.Clone(sum.drawn)
	removed, err := prune(out, 0, all)
	if err != nil {
		return err
	}
	maps.Copy(changed, removed)
	// With no record to go by, which zooms are behind is not known either.
	if len(before.Tiles) == 0 {
		maps.Copy(changed, all)
	}
	for zoom := -1; zoom >= minZoom; zoom-- {
		if all, changed, err = shrink(ctx, out, zoom, all, changed); err != nil {
			return err
		}
		if removed, err = prune(out, zoom, all); err != nil {
			return err
		}
		maps.Copy(changed, removed)
	}
	if err := remember(out, now); err != nil {
		return err
	}
	raw, err := json.Marshal(result{Info: info, UnreadableChunks: len(sum.damaged), KeptTiles: len(sum.kept)})
	if err != nil {
		return err
	}
	// Written last, so that its time says when a whole map was finished.
	return write(filepath.Join(out, propertiesFile), raw)
}

// result is what a finished render says of itself, in the file that marks
// it finished.
type result struct {
	render.Info
	// UnreadableChunks is how many chunks had a part that would not read,
	// and KeptTiles how many tiles still show an earlier render for it.
	UnreadableChunks int `json:"unreadableChunks"`
	KeptTiles        int `json:"keptTiles"`
}

// sweep is what became of the zoom-0 tiles.
type sweep struct {
	// drawn has something on it; kept is from an earlier render, because
	// what is there now could not be read.
	drawn, kept, damagedTiles map[image.Point]bool
	damaged                   map[chunks.Pos]bool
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

// draw writes the zoom-0 tiles. A tile that comes out empty over chunks
// that could not be read is left as it was: the old picture is the last
// record of that ground the map has.
func (r *Renderer) draw(ctx context.Context, drawer *layers.Renderer, spec layers.Spec, wanted map[image.Point]bool, out string) (sweep, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan image.Point)
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		sum = sweep{
			drawn: map[image.Point]bool{}, kept: map[image.Point]bool{}, damagedTiles: map[image.Point]bool{},
			damaged: map[chunks.Pos]bool{},
		}
		failed error
	)
	for range max(r.Workers, 1) {
		wg.Go(func() {
			for at := range jobs {
				data, timings, ok, err := tile(drawer, spec, at)
				keep := false
				switch {
				case err != nil:
				case ok:
					err = write(tilePath(out, 0, at), data)
				case slices.ContainsFunc(timings.Damaged, func(p chunks.Pos) bool { return tileOf(p) == at }):
					// One that does not decode is no picture to keep, and
					// would stop every zoom built over it. One that cannot
					// be opened or read may be a good one, so that fails
					// the render and leaves it where it is.
					_, rerr := read(tilePath(out, 0, at))
					keep = rerr == nil
					var file *fs.PathError
					if errors.As(rerr, &file) && !errors.Is(rerr, fs.ErrNotExist) {
						err = rerr
					}
				}
				mu.Lock()
				for _, p := range timings.Damaged {
					sum.damaged[p] = true
					sum.damagedTiles[at] = true
				}
				switch {
				case err != nil && failed == nil:
					failed = err
					cancel()
				case err == nil && ok:
					sum.drawn[at] = true
				case keep:
					sum.kept[at] = true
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
		return sum, failed
	}
	return sum, ctx.Err()
}

// tile draws one zoom-0 tile. A record the reader did not expect costs
// this render and not the process.
func tile(drawer *layers.Renderer, spec layers.Spec, at image.Point) (data []byte, t layers.Timings, ok bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("drawing tile %d,%d panicked: %v\n%s", at.X, at.Y, p, debug.Stack())
		}
	}()
	return drawer.Tile(spec, 0, at.X, at.Y)
}

// tileOf is the zoom-0 tile a chunk is drawn on.
func tileOf(p chunks.Pos) image.Point {
	return image.Pt(floorDiv(int(p.X), tileChunks), floorDiv(int(p.Z), tileChunks))
}

// shrink puts together the tiles of zoom from the four each covers one zoom
// in: those with a child that changed, and any that is not there. It returns
// the tiles the zoom has and those of them that may now differ.
func shrink(ctx context.Context, out string, zoom int, children, changed map[image.Point]bool) (map[image.Point]bool, map[image.Point]bool, error) {
	parents, stale := map[image.Point]bool{}, map[image.Point]bool{}
	for at := range children {
		parents[parentOf(at)] = true
	}
	for at := range changed {
		stale[parentOf(at)] = true
	}
	for at := range parents {
		// One that is to be put together anyway need not be readable, and
		// one that cannot be read is put together again from its children.
		if stale[at] {
			continue
		}
		if _, there, err := whole(tilePath(out, zoom, at)); err != nil || !there {
			stale[at] = true
		}
	}
	const half = layers.TileSize / 2
	full := image.NewNRGBA(image.Rect(0, 0, layers.TileSize*2, layers.TileSize*2))
	small := image.NewNRGBA(image.Rect(0, 0, layers.TileSize, layers.TileSize))
	for at := range stale {
		if !parents[at] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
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
					return nil, nil, err
				}
				to := image.Rect(dx*half*2, dy*half*2, dx*half*2+layers.TileSize, dy*half*2+layers.TileSize)
				draw.Draw(full, to, img, image.Point{}, draw.Src)
			}
		}
		halve(full, small)
		var data bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&data, small); err != nil {
			return nil, nil, err
		}
		if err := write(tilePath(out, zoom, at), data.Bytes()); err != nil {
			return nil, nil, err
		}
	}
	return parents, stale, nil
}

func parentOf(at image.Point) image.Point {
	return image.Pt(floorDiv(at.X, 2), floorDiv(at.Y, 2))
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
	if err := forget(out); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(out, propertiesFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(out, "tiles"))
}

// prune removes the tiles of a zoom that the render did not draw, and says
// which it removed.
func prune(out string, zoom int, keep map[image.Point]bool) (map[image.Point]bool, error) {
	removed := map[image.Point]bool{}
	return removed, render.Tiles(out, format, func(t render.Tile, path string) error {
		at := image.Pt(t.X, t.Y)
		if t.Zoom != zoom || keep[at] {
			return nil
		}
		removed[at] = true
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
