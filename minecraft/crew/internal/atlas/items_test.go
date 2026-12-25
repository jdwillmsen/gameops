package atlas

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func itemPixel(t *testing.T, a *Atlas, r Rect) color.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(a.ItemPNG()))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	x := int((r[0] + r[2]) / 2 * float32(b.Dx()))
	y := int((r[1] + r[3]) / 2 * float32(b.Dy()))
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func TestItemSheetUsesTheItemTexture(t *testing.T) {
	a := buildFixture(t)
	items := a.Items()
	if got := itemPixel(t, a, items.Items["minecraft:gem"]); got != (color.NRGBA{200, 30, 60, 255}) {
		t.Errorf("gem = %v", got)
	}
	// A tall strip contributes its first frame.
	if got := itemPixel(t, a, items.Items["minecraft:wand"]); got != (color.NRGBA{30, 200, 60, 255}) {
		t.Errorf("wand = %v", got)
	}
	// The item's own picture wins over the block of the same name.
	if got := itemPixel(t, a, items.Items["minecraft:torch"]); got != (color.NRGBA{240, 200, 20, 255}) {
		t.Errorf("torch = %v", got)
	}
}

// A shared key's later list entries are reachable under the item names their
// files are named for, including the renamed wooden_ and colour_bed forms.
func TestItemSheetNamesListedPicturesByFile(t *testing.T) {
	a := buildFixture(t)
	items := a.Items()
	for name, want := range map[string]color.NRGBA{
		"minecraft:wood_staff":   {90, 60, 30, 255},
		"minecraft:wooden_staff": {90, 60, 30, 255},
		"minecraft:bed_teal":     {20, 150, 150, 255},
		"minecraft:teal_bed":     {20, 150, 150, 255},
		"minecraft:gem":          {200, 30, 60, 255},
	} {
		r, ok := items.Items[name]
		if !ok {
			t.Errorf("%s has no picture", name)
			continue
		}
		if got := itemPixel(t, a, r); got != want {
			t.Errorf("%s pixel = %v, want %v", name, got, want)
		}
	}
}

func TestItemSheetFallsBackToTheBlockFace(t *testing.T) {
	a := buildFixture(t)
	want := sample(t, a, block(t, a, "minecraft:stone").Side.UV)
	r, ok := a.Items().Items["minecraft:stone"]
	if !ok {
		t.Fatal("stone has no item entry")
	}
	if got := itemPixel(t, a, r); got != want {
		t.Errorf("stone = %v, want the block face %v", got, want)
	}
	if _, ok := a.Items().Items["minecraft:six_sided"]; !ok {
		t.Error("a block with six faces has no item entry")
	}
}

func TestItemSheetLeavesUnknownItemsToThePlaceholder(t *testing.T) {
	a := buildFixture(t)
	items := a.Items()
	if _, ok := items.Items["minecraft:ember"]; ok {
		t.Error("an item whose texture is missing got an entry")
	}
	if _, ok := items.Items["minecraft:nothing"]; ok {
		t.Error("an invented item got an entry")
	}
	if got := itemPixel(t, a, items.Placeholder); got != (color.NRGBA{0x8b, 0x8b, 0x8b, 255}) {
		t.Errorf("placeholder = %v", got)
	}
	img, _ := png.Decode(bytes.NewReader(a.ItemPNG()))
	if items.Width != img.Bounds().Dx() || items.Height != img.Bounds().Dy() || items.TileSize != 4 {
		t.Errorf("table %dx%d tile %d vs image %v", items.Width, items.Height, items.TileSize, img.Bounds())
	}
}

func TestItemSheetWithoutAnItemIndexStillHasBlocks(t *testing.T) {
	pack := t.TempDir()
	if err := os.CopyFS(pack, os.DirFS("testdata/pack")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(pack, "textures", "item_texture.json")); err != nil {
		t.Fatal(err)
	}
	a, err := BuildWithOptions(pack, Options{TileSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Items().Items["minecraft:stone"]; !ok {
		t.Error("no block entries without an item index")
	}
}

func TestItemSheetSurvivesTheCache(t *testing.T) {
	gh := fixtureGitHub(t)
	cache := t.TempDir()
	opts := Options{TileSize: 4}
	first, _, err := Ensure(context.Background(), gh.fetcher(), "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatal(err)
	}
	gh.Close()
	second, _, err := Ensure(context.Background(), gh.fetcher(), "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatalf("cached ensure: %v", err)
	}
	if !bytes.Equal(first.ItemPNG(), second.ItemPNG()) || !reflect.DeepEqual(first.Items(), second.Items()) {
		t.Error("cached item sheet differs")
	}
}

// An entry saved before the sheet existed has no way to produce one, so it
// must read as missing and be rebuilt.
func TestLoadAtlasFlagsAnEntryWithoutItems(t *testing.T) {
	dir := t.TempDir()
	if err := buildFixture(t).Save(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, itemsTableFile)); err != nil {
		t.Fatal(err)
	}
	a, err := LoadAtlas(dir)
	if err != nil {
		t.Fatalf("the block atlas should still load: %v", err)
	}
	if a.ItemsErr() == nil {
		t.Error("an entry with no item table reports no item error")
	}
}

// A broken item index costs the item sheet, never the terrain, and is not
// cached as complete.
func TestABrokenItemIndexKeepsTheBlockAtlas(t *testing.T) {
	pack := t.TempDir()
	if err := os.CopyFS(pack, os.DirFS("testdata/pack")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pack, "textures", "item_texture.json"), []byte("{ not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := BuildWithOptions(pack, Options{TileSize: 4})
	if err != nil {
		t.Fatalf("build failed on a broken item index: %v", err)
	}
	if a.ItemsErr() == nil || len(a.Table().Blocks) == 0 {
		t.Fatalf("items err %v, blocks %d", a.ItemsErr(), len(a.Table().Blocks))
	}
	dir := t.TempDir()
	if err := a.Save(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, itemsTableFile)); !os.IsNotExist(err) {
		t.Errorf("an atlas without items saved an item table: %v", err)
	}
}

func TestOnlyWholeBlocksDropAsCubes(t *testing.T) {
	const tile = 4
	// Four tiles: grey, holed (left empty), red and blue.
	sheet := image.NewNRGBA(image.Rect(0, 0, 4*tile, tile))
	for i, c := range []color.NRGBA{{200, 200, 200, 255}, {}, {200, 0, 0, 255}, {0, 0, 200, 255}} {
		draw.Draw(sheet, image.Rect(i*tile, 0, (i+1)*tile, tile), image.NewUniform(c), image.Point{}, draw.Src)
	}
	face := func(i int) Face { return Face{UV: Rect{float32(i) / 4, 0, float32(i+1) / 4, 1}} }
	block := func(model string, f Face) Block { return Block{Up: f, Side: f, Down: f, South: f, Model: model} }
	sides := block(ModelCube, face(0))
	sides.Up, sides.Down, sides.South, sides.Tint = face(0), face(2), face(3), TintGrass
	sides.Up.Tinted = true
	tbl := Table{Width: 4 * tile, Height: tile, Blocks: map[string]Block{
		"minecraft:stone":        block(ModelCube, face(0)),
		"minecraft:sided":        sides,
		"minecraft:poppy":        block(ModelCross, face(0)),
		"minecraft:web":          block(ModelCube, face(1)),
		"minecraft:glass":        block(ModelCube, face(1)),
		"minecraft:stone_button": block(ModelCube, face(0)),
		"minecraft:zombie_head":  block(ModelCube, face(0)),
		"minecraft:frame":        block(ModelCube, face(0)),
		"minecraft:oak_shelf":    block(ModelCube, face(0)),
		"minecraft:lectern":      block(ModelCube, face(0)),
		"minecraft:pumpkin":      sides,
		"minecraft:barrel":       {Up: face(0), Side: face(0), Down: face(0), North: face(2), East: face(0), South: face(3), Model: ModelCube},
	}}
	encoded, items, err := buildItems(t.TempDir(), tile, tbl, sheet)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"stone": true, "glass": true, "poppy": false, "web": false,
		"stone_button": false, "zombie_head": false, "frame": false, "oak_shelf": false, "lectern": false,
	} {
		if _, got := items.Cubes["minecraft:"+name]; got != want {
			t.Errorf("%s drops as a cube: %v, want %v", name, got, want)
		}
	}
	img, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	corners := func(name string) (got [4]color.NRGBA) {
		for i, r := range items.Cubes["minecraft:"+name] {
			x, y := int(r[0]*float32(items.Width)), int(r[1]*float32(items.Height))
			got[i] = color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
		}
		return got
	}
	got := corners("sided")
	red, blue, plain := color.NRGBA{200, 0, 0, 255}, color.NRGBA{0, 0, 200, 255}, color.NRGBA{200, 200, 200, 255}
	if barrel, want := corners("barrel"), [4]color.NRGBA{red, plain, blue, plain}; barrel != want {
		t.Errorf("barrel: %v, want %v", barrel, want)
	}
	if front := corners("pumpkin")[3]; front != plain {
		t.Errorf("an uncarved pumpkin's front: %v, want its side", front)
	}
	grass := (&Atlas{table: tbl}).TintColor(TintGrass, DefaultTemperature, DefaultDownfall)
	grey := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	grey.SetNRGBA(0, 0, color.NRGBA{200, 200, 200, 255})
	top := multiply(grey, grass).NRGBAAt(0, 0)
	want := [4]color.NRGBA{top, {200, 200, 200, 255}, {200, 0, 0, 255}, {0, 0, 200, 255}}
	if got != want {
		t.Errorf("top, side, bottom, front: %v, want %v", got, want)
	}
}
