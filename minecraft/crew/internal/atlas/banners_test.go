package atlas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildEntitiesPacksBannerTextures(t *testing.T) {
	root := fixturePack(t)
	writePNG(t, root, "textures/entity/banner/banner_base.png", 64, 64)
	writePNG(t, root, "textures/entity/banner/banner_creeper.png", 64, 64)
	// Neither a lighting map, a sheet beside them nor an oversized picture is
	// a pattern.
	writePNG(t, root, "textures/entity/banner/banner_base_mers.png", 64, 64)
	writePNG(t, root, "textures/entity/banner/banner.png", 512, 512)
	writePNG(t, root, "textures/entity/banner/banner_huge.png", 512, 64)
	writeFile(t, root, "textures/entity/banner/banner_broken.png", "not a picture")

	_, tbl, err := buildEntities(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(tbl.Banners) != 2 {
		t.Fatalf("banners = %v, want base and creeper", tbl.Banners)
	}
	for _, key := range []string{"base", "creeper"} {
		r := tbl.Banners[key]
		if r[2]-r[0] != 64 || r[3]-r[1] != 64 || r[2] > float32(tbl.Width) || r[3] > float32(tbl.Height) {
			t.Errorf("%s rect %v on a %dx%d sheet", key, r, tbl.Width, tbl.Height)
		}
	}
}

// The page draws the plain shape where the sheet has no banner pictures, so a
// pack without them must still build.
func TestBuildEntitiesWithoutBannerTextures(t *testing.T) {
	_, tbl, err := buildEntities(fixturePack(t))
	if err != nil || tbl.Banners != nil || len(tbl.Models) == 0 {
		t.Fatalf("banners %v models %d err %v", tbl.Banners, len(tbl.Models), err)
	}
}

func TestWantedBanner(t *testing.T) {
	for rel, want := range map[string]bool{
		"textures/entity/banner/banner_base.tga":              true,
		"textures/entity/banner/banner_flow.png":              true,
		"textures/entity/banner/banner_base_mers.tga":         false,
		"textures/entity/banner/banner_mers.tga":              false,
		"textures/entity/banner/banner.tga":                   false,
		"textures/entity/banner/banner_base.texture_set.json": false,
		"textures/entity/banner_base.tga":                     false,
	} {
		if got := wantedBanner(rel); got != want {
			t.Errorf("wantedBanner(%q) = %v, want %v", rel, got, want)
		}
	}
}

// A sheet cached before banners is rebuilt, but keeps the table version, so an
// older image sharing the cache still reads what this image writes.
func TestSheetWithoutExtrasIsRebuiltButStillReadable(t *testing.T) {
	dir := t.TempDir()
	a := &Atlas{png: []byte("p"), table: Table{Version: tableVersion, Revision: tableRevision}, itemPNG: []byte("i"), items: ItemTable{},
		entPNG: []byte("e"), entities: EntityTable{Version: entityTableVersion, Width: 1, Height: 1, Models: map[string]EntityModel{"minecraft:x": {Height: 1}}}}
	if err := a.Save(dir); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadAtlas(dir); err != nil || !got.Complete() {
		t.Fatalf("a fresh save: %v complete %v", err, got != nil && got.Complete())
	}

	path := filepath.Join(dir, entTableFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["version"] != float64(3) {
		t.Fatalf("stored version %v; an older image refuses anything above 3", doc["version"])
	}
	delete(doc, "extras")
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadAtlas(dir)
	if err != nil || got.EntitiesErr() != nil || got.Complete() {
		t.Fatalf("err %v entities %v complete %v; want served and rebuilt", err, got.EntitiesErr(), got.Complete())
	}
}
