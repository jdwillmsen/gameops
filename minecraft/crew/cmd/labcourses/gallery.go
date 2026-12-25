package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

// The gallery shows every embedded blueprint on its own numbered pad, north
// of the flat square's north end, east of both arenas. Pads are filled west to east, then north to south, in
// name order.
const (
	galleryX    = 304
	galleryZ    = -860
	galleryPad  = 24
	galleryRoad = 4
	galleryCols = 5
	galleryRows = 6
	// galleryClear is cleared above the floor, past the tallest pad.
	galleryClear = 24

	// The layout marker is a row of blocks in the floor of the first road
	// across the field.
	galleryMarkerX   = galleryX
	galleryMarkerZ   = galleryZ + galleryPad + 1
	galleryMarkerLen = 8
)

// markerPalette gives each marker block four bits. Concrete has no states and
// stays where it is put.
var markerPalette = [16]string{
	"white_concrete", "orange_concrete", "magenta_concrete", "light_blue_concrete",
	"yellow_concrete", "lime_concrete", "pink_concrete", "gray_concrete",
	"light_gray_concrete", "cyan_concrete", "purple_concrete", "blue_concrete",
	"brown_concrete", "green_concrete", "red_concrete", "black_concrete",
}

var galleryBounds = box{
	galleryX, galleryZ,
	galleryX + galleryCols*galleryPad + (galleryCols-1)*galleryRoad - 1,
	galleryZ + galleryRows*galleryPad + (galleryRows-1)*galleryRoad - 1,
}

type galleryPlot struct {
	number int
	bp     *blueprint.Blueprint
	// x, z is the pad's corner; ox, oz the blueprint's, centred on it.
	x, z, ox, oz int
}

func galleryPlots() ([]galleryPlot, error) {
	bps, err := galleryBlueprints()
	if err != nil {
		return nil, err
	}
	return layOutGallery(bps)
}

func galleryBlueprints() ([]*blueprint.Blueprint, error) {
	entries, err := fs.ReadDir(blueprints.Files, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]*blueprint.Blueprint, len(names))
	for i, name := range names {
		if out[i], err = blueprint.LoadFS(blueprints.Files, name); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return out, nil
}

// layOutGallery gives each blueprint its pad, in the order given.
func layOutGallery(bps []*blueprint.Blueprint) ([]galleryPlot, error) {
	if len(bps) > galleryCols*galleryRows {
		return nil, fmt.Errorf("%d blueprints, the gallery has %d pads", len(bps), galleryCols*galleryRows)
	}
	out := make([]galleryPlot, len(bps))
	for i, bp := range bps {
		// One block of each pad's front edge is left for its label.
		if bp.Size.X > galleryPad-2 || bp.Size.Z > galleryPad-2 || bp.Size.Y > galleryClear {
			return nil, fmt.Errorf("%s does not fit a gallery pad", bp.Name)
		}
		x := galleryX + (i%galleryCols)*(galleryPad+galleryRoad)
		z := galleryZ + (i/galleryCols)*(galleryPad+galleryRoad)
		out[i] = galleryPlot{number: i + 1, bp: bp, x: x, z: z,
			ox: x + (galleryPad-bp.Size.X)/2, oz: z + (galleryPad-bp.Size.Z)/2}
	}
	return out, nil
}

func buildGallery(b *builder) {
	plots, err := galleryPlots()
	if err != nil {
		// The blueprints are embedded and tested, so this is a broken build.
		panic(err)
	}
	// The marker is cleared before anything changes and written after all of
	// it, so a gallery only partly built carries none.
	b.fill(galleryMarkerX, ground, galleryMarkerZ, galleryMarkerX+galleryMarkerLen-1, ground, galleryMarkerZ, "grass_path")
	stampGallery(b, plots)
	for i, block := range galleryMarker(plots) {
		b.set(galleryMarkerX+i, ground, galleryMarkerZ, block)
	}
}

// galleryMarker fingerprints every command that stamps the gallery and every
// line that checks it, so checks from a build that would put anything
// elsewhere, or drive it differently, do not accept what stands there.
func galleryMarker(plots []galleryPlot) []string {
	var b builder
	stampGallery(&b, plots)
	var all bytes.Buffer
	all.WriteString(strings.Join(b.cmds, "\n") + "\n")
	writeGalleryChecks(&all, plots)
	sum := sha256.Sum256(all.Bytes())
	out := make([]string, galleryMarkerLen)
	for i := range out {
		out[i] = markerPalette[sum[i/2]>>(4*(i%2))&0x0f]
	}
	return out
}

// stampGallery is the whole gallery but its marker.
func stampGallery(b *builder, plots []galleryPlot) {
	r := galleryBounds
	b.fill(r.x0, ground+1, r.z0, r.x1, ground+galleryClear, r.z1, "air")
	b.fill(r.x0, ground, r.z0, r.x1, ground, r.z1, "grass_path")
	for _, p := range plots {
		b.fill(p.x, ground, p.z, p.x+galleryPad-1, ground, p.z+galleryPad-1, "smooth_stone")
		stampCells(b, p.bp, p.ox, p.oz, 0)
		x, z := p.x+galleryPad/2, p.z
		b.raw("kill @e[type=armor_stand,x=%d,y=%d,z=%d,dx=0,dy=1,dz=0]", x, ground+1, z)
		b.raw("summon armor_stand %d %d %d 0 0 minecraft:entity_spawned \"%d %s\"", x, ground+1, z, p.number, strings.ReplaceAll(p.bp.Name, "_", " "))
	}
	// Light blocks keep hostile mobs off the pads; "keep" leaves a build's
	// own blocks where they are.
	for x := r.x0 + 4; x <= r.x1; x += 8 {
		for z := r.z0 + 4; z <= r.z1; z += 8 {
			b.fill(x, ground+3, z, x, ground+3, z, "light_block_15", "keep")
		}
	}
}

// printGalleryChecks writes what lab/redstone-check.sh runs against a built
// gallery: the "area" to keep loaded, the "require" probes that must hold
// before anything is written, then the checks. Each check is a "check <name>" line followed by its commands:
// "expect" must fail before "load" and "set" and succeed after them, and
// "reset" puts the pad's circuit back.
func printGalleryChecks(out io.Writer) error {
	plots, err := galleryPlots()
	if err != nil {
		return err
	}
	for _, a := range galleryAreas() {
		fmt.Fprintf(out, "area %d %d %d %d\n", a.x0, a.z0, a.x1, a.z1)
	}
	// Only a gallery fully built from this layout has the marker. Over any
	// other, a check could write into the wrong exhibit and leave it there.
	for i, block := range galleryMarker(plots) {
		fmt.Fprintf(out, "require testforblock %d %d %d %s\n", galleryMarkerX+i, ground, galleryMarkerZ, block)
	}
	writeGalleryChecks(out, plots)
	return nil
}

// writeGalleryChecks is everything in the checks but the areas and the marker.
func writeGalleryChecks(out io.Writer, plots []galleryPlot) {
	// The marker outlasts damage done later, so the floor the checks stand on
	// is looked at too.
	fmt.Fprintf(out, "require testforblock %d %d %d grass_path\n", galleryX+galleryPad, ground, galleryZ)
	for _, p := range plots {
		if len(p.bp.Checks) > 0 {
			fmt.Fprintf(out, "require testforblock %d %d %d smooth_stone\n", p.x, ground, p.z)
		}
		n := 0
		at := func(q blueprint.Position) (int, int, int) { return p.ox + q.X, ground + q.Y + 1, p.oz + q.Z }
		for _, c := range p.bp.Checks {
			n++
			fmt.Fprintf(out, "check %s#%d\n", p.bp.Name, n)
			x, y, z := at(c.Expect)
			fmt.Fprintf(out, "expect testforblock %d %d %d %s%s\n", x, y, z, c.Expected.Name, formatStates(c.Expected.States))
			for _, l := range c.Items {
				x, y, z := at(l.At)
				fmt.Fprintf(out, "load %s\n", loadCommand(x, y, z, l))
				fmt.Fprintf(out, "reset replaceitem block %d %d %d slot.container %d air\n", x, y, z, l.Slot)
			}
			x, y, z = at(c.Set)
			fmt.Fprintf(out, "set setblock %d %d %d %s%s\n", x, y, z, c.Block.Name, formatStates(c.Block.States))
			was := p.bp.BlockAt(c.Set)
			fmt.Fprintf(out, "reset setblock %d %d %d %s%s\n", x, y, z, was.Name, formatStates(was.States))
		}
	}
}

func galleryAreas() []box { return tickingAreas(galleryBounds) }
