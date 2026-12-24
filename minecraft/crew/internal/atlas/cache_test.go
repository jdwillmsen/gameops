package atlas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

var sheetHash = regexp.MustCompile(`-[0-9a-f]{16}\.png$`)

func fixtureGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	var tree []treeEntry
	files := map[string]string{}
	err := filepath.WalkDir("testdata/pack", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel("testdata/pack", p)
		data, err := os.ReadFile(p)
		repoPath := "resource_pack/" + filepath.ToSlash(rel)
		tree = append(tree, blob(repoPath))
		files[repoPath] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return newFakeGitHub(t, tree, files)
}

func TestEnsureBuildsOnceAndReloadsFromCache(t *testing.T) {
	gh := fixtureGitHub(t)
	cache := t.TempDir()
	f := gh.fetcher()
	opts := Options{TileSize: 4}

	first, pack, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatal(err)
	}
	if pack.Tag != "v1.26.50.4" || pack.Dir != "" || len(first.Table().Blocks) == 0 {
		t.Fatalf("pack %+v, blocks %d", pack, len(first.Table().Blocks))
	}

	// Without the network the built atlas alone must serve.
	gh.Close()
	second, _, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatalf("cached ensure: %v", err)
	}
	if !bytes.Equal(first.PNG(), second.PNG()) {
		t.Error("cached PNG differs")
	}
	if !reflect.DeepEqual(first.Table(), second.Table()) {
		t.Error("cached table differs")
	}
	if got := second.TintColor(TintGrass, 1, 1); got != first.TintColor(TintGrass, 1, 1) {
		t.Errorf("cached colour maps differ: %v", got)
	}
}

// An entry cached before the item sheet existed is rebuilt, but when the
// rebuild cannot fetch, its terrain still serves.
func TestEnsureFallsBackToAnEntryWithoutItems(t *testing.T) {
	gh := fixtureGitHub(t)
	cache := t.TempDir()
	f := gh.fetcher()
	opts := Options{TileSize: 4}
	first, pack, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cache, pack.Tag, atlasSubdir, itemsTableFile)); err != nil {
		t.Fatal(err)
	}
	gh.Close()
	got, _, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil {
		t.Fatalf("no fallback: %v", err)
	}
	if !bytes.Equal(got.PNG(), first.PNG()) || got.ItemsErr() == nil {
		t.Errorf("fallback png equal %v, items err %v", bytes.Equal(got.PNG(), first.PNG()), got.ItemsErr())
	}
}

func TestEnsureKeepsOnlyTheBuiltAtlasInTheCache(t *testing.T) {
	gh := fixtureGitHub(t)
	cache := t.TempDir()
	if _, _, err := Ensure(context.Background(), gh.fetcher(), "1.26.52.3", cache, Options{TileSize: 4}); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := filepath.WalkDir(cache, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(cache, p)
		got = append(got, sheetHash.ReplaceAllString(filepath.ToSlash(rel), "-*.png"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"index.json", "v1.26.50.4/atlas/atlas-*.png", "v1.26.50.4/atlas/entities.failed", "v1.26.50.4/atlas/items-*.png", "v1.26.50.4/atlas/items.json", "v1.26.50.4/atlas/table.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cache holds %v, want %v", got, want)
	}
}

func TestLoadRejectsStaleTableVersion(t *testing.T) {
	a := buildFixture(t)
	dir := t.TempDir()
	a.table.Version = tableVersion - 1
	if err := a.Save(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAtlas(dir); err == nil {
		t.Fatal("stale cache entry should not load")
	}
}

func TestSaveRemovesStaleEntityFilesWhenThereAreNone(t *testing.T) {
	dir := t.TempDir()
	a := &Atlas{png: []byte("p"), table: Table{Version: tableVersion, Revision: tableRevision}, entPNG: []byte("e"), entities: EntityTable{Version: entityTableVersion}}
	if err := a.Save(dir); err != nil {
		t.Fatal(err)
	}
	b := &Atlas{png: []byte("p"), table: Table{Version: tableVersion, Revision: tableRevision}, entitiesErr: errors.New("no models")}
	if err := b.Save(dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{entPNGFile, entTableFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s survived", f)
		}
	}
	got, err := LoadAtlas(dir)
	if err != nil || got.EntitiesErr() == nil || !got.entitiesFailed {
		t.Fatalf("load = %v, err %v, failed %v", got, err, got != nil && got.entitiesFailed)
	}
}

// A pack whose entity build fails is not downloaded again at every start.
func TestEnsureDoesNotRefetchForAFailedEntityBuildAndReportsFallbacks(t *testing.T) {
	gh := fixtureGitHub(t)
	cache := t.TempDir()
	f := gh.fetcher()
	opts := Options{TileSize: 4}
	first, _, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil || first.EntitiesErr() == nil {
		t.Fatalf("first = %v, %v", first, err)
	}
	gh.Close()
	var fell []error
	opts.OnFallback = func(err error) { fell = append(fell, err) }
	second, _, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts)
	if err != nil || len(fell) != 0 || second.EntitiesErr() == nil {
		t.Fatalf("second = %v, err %v, fallbacks %v", second, err, fell)
	}

	// An entry that lacks its items is rebuilt, and the failure is reported.
	if err := os.Remove(filepath.Join(cache, testTag, atlasSubdir, itemsTableFile)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Ensure(context.Background(), f, "1.26.52.3", cache, opts); err != nil || len(fell) != 1 {
		t.Fatalf("err %v, fallbacks %v", err, fell)
	}
}

// A unit can read the cache between a save writing the new picture and its
// table; it must still get the picture the table it read describes.
func TestAHalfSavedAtlasKeepsTableAndPictureTogether(t *testing.T) {
	dir := t.TempDir()
	save := func(png string) {
		t.Helper()
		a := &Atlas{png: []byte(png), itemPNG: []byte("items " + png), entPNG: []byte("ents " + png),
			table:    Table{Version: tableVersion, TileSize: 4},
			entities: EntityTable{Version: entityTableVersion}}
		if err := a.Save(dir); err != nil {
			t.Fatal(err)
		}
	}
	save("first")
	docs := map[string][]byte{}
	for _, f := range []string{atlasTableFile, itemsTableFile, entTableFile} {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		docs[f] = data
	}
	save("second")
	for f, data := range docs {
		if err := os.WriteFile(filepath.Join(dir, f), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadAtlas(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.png) != "first" || string(got.itemPNG) != "items first" || string(got.entPNG) != "ents first" {
		t.Errorf("sheets %q %q %q", got.png, got.itemPNG, got.entPNG)
	}
}

func TestSaveKeepsAtMostTheReplacedSheet(t *testing.T) {
	dir := t.TempDir()
	for _, png := range []string{"one", "two", "three"} {
		a := &Atlas{png: []byte(png), itemPNG: []byte(png), entPNG: []byte(png)}
		if err := a.Save(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"atlas", "items", "entities"} {
		got, err := filepath.Glob(filepath.Join(dir, kind+"*.png"))
		if err != nil || len(got) != 2 {
			t.Errorf("%s sheets %v (%v)", kind, got, err)
		}
	}
}

func TestLoadsAnEntryWrittenWithFixedSheetNames(t *testing.T) {
	dir := t.TempDir()
	a := &Atlas{png: []byte("old"), itemPNG: []byte("old items"), entPNG: []byte("old ents"),
		table:    Table{Version: tableVersion, TileSize: 4},
		entities: EntityTable{Version: entityTableVersion}}
	for name, data := range map[string]any{atlasPNGFile: a.png, itemsPNGFile: a.itemPNG, entPNGFile: a.entPNG,
		atlasTableFile: a.table, itemsTableFile: a.items, entTableFile: a.entities} {
		raw, ok := data.([]byte)
		if !ok {
			var err error
			if raw, err = json.Marshal(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadAtlas(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.png) != "old" || string(got.itemPNG) != "old items" || string(got.entPNG) != "old ents" {
		t.Errorf("sheets %q %q %q", got.png, got.itemPNG, got.entPNG)
	}
}
