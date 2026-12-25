package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

func TestGalleryShowsEveryBlueprintOnItsOwnLabelledPad(t *testing.T) {
	plots, err := galleryPlots()
	if err != nil {
		t.Fatal(err)
	}
	if len(plots) < 20 {
		t.Fatalf("%d blueprints, want at least 20", len(plots))
	}
	kinds := map[string]int{}
	for _, p := range plots {
		kinds[p.bp.Kind]++
		if p.ox < p.x || p.oz <= p.z || p.ox+p.bp.Size.X > p.x+galleryPad || p.oz+p.bp.Size.Z > p.z+galleryPad {
			t.Errorf("%s leaves its pad or covers its label", p.bp.Name)
		}
	}
	for kind, least := range map[string]int{"house": 6, "redstone": 6, "farm": 4, "infrastructure": 4} {
		if kinds[kind] < least {
			t.Errorf("%d %s blueprints, want at least %d", kinds[kind], kind, least)
		}
	}
	var b builder
	buildGallery(&b)
	labels := 0
	for _, c := range b.cmds {
		if strings.HasPrefix(c, "summon armor_stand") {
			labels++
		}
	}
	if labels != len(plots) {
		t.Errorf("%d labels for %d pads", labels, len(plots))
	}
}

func markerOf(t *testing.T, edit func(bps []*blueprint.Blueprint)) []string {
	t.Helper()
	bps, err := galleryBlueprints()
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(bps)
	}
	plots, err := layOutGallery(bps)
	if err != nil {
		t.Fatal(err)
	}
	return galleryMarker(plots)
}

func named(t *testing.T, bps []*blueprint.Blueprint, name string) *blueprint.Blueprint {
	t.Helper()
	for _, bp := range bps {
		if bp.Name == name {
			return bp
		}
	}
	t.Fatalf("no blueprint %s", name)
	return nil
}

func TestGalleryMarkerFollowsTheLayout(t *testing.T) {
	base := markerOf(t, nil)
	if len(base) != galleryMarkerLen {
		t.Fatalf("%d marker blocks, want %d", len(base), galleryMarkerLen)
	}
	for range 3 {
		if again := markerOf(t, nil); !slices.Equal(base, again) {
			t.Fatalf("marker is not deterministic: %v, then %v", base, again)
		}
	}
	entry := func(t *testing.T, bp *blueprint.Blueprint, name string) *blueprint.Block {
		t.Helper()
		for i := range bp.Palette {
			if bp.Palette[i].Name == name {
				return &bp.Palette[i]
			}
		}
		t.Fatalf("%s has no %s", bp.Name, name)
		return nil
	}
	sample := func(t *testing.T, bps []*blueprint.Blueprint) *blueprint.Blueprint {
		return named(t, bps, "redstone_sample")
	}
	for what, edit := range map[string]func(*testing.T, []*blueprint.Blueprint){
		"block": func(t *testing.T, bps []*blueprint.Blueprint) {
			entry(t, sample(t, bps), "stone").Name = "cobblestone"
		},
		"state": func(t *testing.T, bps []*blueprint.Blueprint) {
			entry(t, sample(t, bps), "lever").States["open_bit"] = true
		},
		"order": func(_ *testing.T, bps []*blueprint.Blueprint) { bps[0], bps[1] = bps[1], bps[0] },
		"name":  func(t *testing.T, bps []*blueprint.Blueprint) { sample(t, bps).Name = "redstone_example" },
		"size":  func(t *testing.T, bps []*blueprint.Blueprint) { widen(sample(t, bps), 2) },
		"check": func(t *testing.T, bps []*blueprint.Blueprint) {
			sample(t, bps).Checks[0].Expected.Name = "redstone_lamp"
		},
		"no check": func(t *testing.T, bps []*blueprint.Blueprint) { sample(t, bps).Checks = nil },
	} {
		t.Run(what, func(t *testing.T) {
			got := markerOf(t, func(bps []*blueprint.Blueprint) { edit(t, bps) })
			if slices.Equal(base, got) {
				t.Errorf("marker unchanged: %v", got)
			}
		})
	}
}

// widen adds columns of air on the +x side.
func widen(bp *blueprint.Blueprint, columns int) {
	for y, layer := range bp.Layers {
		var out strings.Builder
		for z := range bp.Size.Z {
			out.WriteString(layer[z*bp.Size.X : (z+1)*bp.Size.X])
			out.WriteString(strings.Repeat("0", columns))
		}
		bp.Layers[y] = out.String()
	}
	bp.Size.X += columns
}

// markerCommands is what buildGallery should end with.
func markerCommands(t *testing.T) []string {
	t.Helper()
	var b builder
	for i, block := range markerOf(t, nil) {
		b.set(galleryMarkerX+i, ground, galleryMarkerZ, block)
	}
	return b.cmds
}

func TestGalleryMarkerIsClearedFirstAndWrittenLast(t *testing.T) {
	var b builder
	buildGallery(&b)
	clear := fmt.Sprintf("fill %d %d %d %d %d %d grass_path",
		galleryMarkerX, ground, galleryMarkerZ, galleryMarkerX+galleryMarkerLen-1, ground, galleryMarkerZ)
	if b.cmds[0] != clear {
		t.Errorf("first command %q, want %q", b.cmds[0], clear)
	}
	want := markerCommands(t)
	if got := b.cmds[len(b.cmds)-len(want):]; !slices.Equal(got, want) {
		t.Errorf("last commands %q, want %q", got, want)
	}
}

// touchesMarker says whether a command names a cell of the marker's row, or a
// box that covers one.
func touchesMarker(t *testing.T, cmd string) bool {
	t.Helper()
	f := strings.Fields(cmd)
	var x0, y0, z0, x1, y1, z1 int
	switch f[0] {
	case "fill":
		mustScan(t, cmd, f[1:7], &x0, &y0, &z0, &x1, &y1, &z1)
	case "setblock":
		mustScan(t, cmd, f[1:4], &x0, &y0, &z0)
		x1, y1, z1 = x0, y0, z0
	case "replaceitem":
		mustScan(t, cmd, f[2:5], &x0, &y0, &z0)
		x1, y1, z1 = x0, y0, z0
	case "summon":
		mustScan(t, cmd, f[2:5], &x0, &y0, &z0)
		x1, y1, z1 = x0, y0, z0
	default:
		return false
	}
	return x0 <= galleryMarkerX+galleryMarkerLen-1 && x1 >= galleryMarkerX &&
		y0 <= ground && y1 >= ground && z0 <= galleryMarkerZ && z1 >= galleryMarkerZ
}

func TestGalleryMarkerOverlapsNothing(t *testing.T) {
	plots, err := galleryPlots()
	if err != nil {
		t.Fatal(err)
	}
	r := galleryBounds
	loaded := func(x, z int) bool {
		return slices.ContainsFunc(galleryAreas(), func(a box) bool { return x >= a.x0 && x <= a.x1 && z >= a.z0 && z <= a.z1 })
	}
	for i := range galleryMarkerLen {
		x, z := galleryMarkerX+i, galleryMarkerZ
		if x < r.x0 || x > r.x1 || z < r.z0 || z > r.z1 || !loaded(x, z) {
			t.Errorf("marker cell %d,%d is outside the gallery's loaded area", x, z)
		}
		for _, p := range plots {
			if x >= p.x && x < p.x+galleryPad && z >= p.z && z < p.z+galleryPad {
				t.Errorf("marker cell %d,%d is on %s's pad", x, z, p.bp.Name)
			}
		}
	}
	// The floor under everything aside, only the clear and the marker itself
	// may write there: not a light block, a label or a pad.
	var b builder
	buildGallery(&b)
	floor := fmt.Sprintf("fill %d %d %d %d %d %d grass_path", r.x0, ground, r.z0, r.x1, ground, r.z1)
	want := markerCommands(t)
	for _, c := range b.cmds[1 : len(b.cmds)-len(want)] {
		if c != floor && touchesMarker(t, c) {
			t.Errorf("%q writes on the marker", c)
		}
	}
	var checks bytes.Buffer
	if err := printGalleryChecks(&checks); err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(checks.String()) {
		f := strings.Fields(line)
		if f[0] != "require" || !strings.HasSuffix(f[len(f)-1], "grass_path") {
			continue
		}
		var x, y, z int
		mustScan(t, line, f[2:5], &x, &y, &z)
		if z == galleryMarkerZ && x >= galleryMarkerX && x < galleryMarkerX+galleryMarkerLen {
			t.Errorf("%q probes a marker cell", line)
		}
	}
}

func TestGalleryChecksRequireTheMarkerTheBuildWrites(t *testing.T) {
	var out bytes.Buffer
	if err := printGalleryChecks(&out); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, c := range markerCommands(t) {
		f := strings.Fields(c)
		want = append(want, fmt.Sprintf("require testforblock %s %s %s %s", f[1], f[2], f[3], f[7]))
	}
	var got []string
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, "require ") && strings.Contains(line, "_concrete") {
			got = append(got, strings.TrimSuffix(line, "\n"))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("requires %q, want %q", got, want)
	}
}
