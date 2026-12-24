package atlas

import (
	"context"
	"crypto/sha256"
	enchex "encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// The PNG names are those of entries written before sheets carried their
	// content hash; such an entry has no "sheet" in its document.
	atlasPNGFile   = "atlas.png"
	atlasTableFile = "table.json"
	itemsPNGFile   = "items.png"
	itemsTableFile = "items.json"
	entPNGFile     = "entities.png"
	entTableFile   = "entities.json"
	entFailedFile  = "entities.failed"
	atlasSubdir    = "atlas"
)

// Each cached document names the sheet it describes, so replacing the document
// swaps both at once and a unit reading during a save never pairs one build's
// table with another's picture.
type (
	storedTable struct {
		Table
		Sheet string `json:"sheet,omitempty"`
	}
	storedItems struct {
		ItemTable
		Sheet string `json:"sheet,omitempty"`
	}
	storedEntities struct {
		EntityTable
		Sheet  string `json:"sheet,omitempty"`
		Extras int    `json:"extras,omitempty"`
	}
)

// Save writes the atlas to dir: table.json and the other documents, each
// naming a sheet file.
func (a *Atlas) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Table last: its presence marks the entry as complete.
	sheet, err := writeSheet(dir, atlasPNGFile, a.png)
	if err != nil {
		return err
	}
	table, err := json.Marshal(storedTable{a.table, sheet})
	if err != nil {
		return err
	}
	// An atlas without items leaves the item files out, so the next start
	// sees an incomplete entry and tries the build again.
	if a.itemsErr == nil {
		if err := saveSheet(dir, itemsPNGFile, itemsTableFile, a.itemPNG, func(sheet string) any {
			return storedItems{a.items, sheet}
		}); err != nil {
			return err
		}
	}
	if a.entitiesErr == nil {
		if err := saveSheet(dir, entPNGFile, entTableFile, a.entPNG, func(sheet string) any {
			return storedEntities{a.entities, sheet, entityExtras}
		}); err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(dir, entFailedFile))
	} else {
		// Files from an earlier build must not outlive it, or the cache would
		// serve models its table no longer describes.
		if err := os.Remove(filepath.Join(dir, entTableFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		pruneSheets(dir, entPNGFile)
		// The failure is remembered so the next start does not download the
		// whole pack again to fail the same way.
		if err := writeAtomic(filepath.Join(dir, entFailedFile), []byte(a.entitiesErr.Error())); err != nil {
			return err
		}
	}
	previous := storedSheet(filepath.Join(dir, atlasTableFile))
	if err := writeAtomic(filepath.Join(dir, atlasTableFile), table); err != nil {
		return err
	}
	pruneSheets(dir, atlasPNGFile, sheet, previous)
	return nil
}

func writeSheet(dir, base string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext) + "-" + enchex.EncodeToString(sum[:8]) + ext
	return name, writeAtomic(filepath.Join(dir, name), data)
}

// saveSheet writes a sheet, then the document naming it, then drops the sheets
// nothing names any more.
func saveSheet(dir, base, docFile string, data []byte, doc func(sheet string) any) error {
	sheet, err := writeSheet(dir, base, data)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(doc(sheet))
	if err != nil {
		return err
	}
	path := filepath.Join(dir, docFile)
	previous := storedSheet(path)
	if err := writeAtomic(path, encoded); err != nil {
		return err
	}
	pruneSheets(dir, base, sheet, previous)
	return nil
}

// storedSheet is the sheet a cached document names, or "" if it names none.
func storedSheet(docPath string) string {
	var doc struct {
		Sheet string `json:"sheet"`
	}
	data, err := os.ReadFile(docPath)
	if err != nil || json.Unmarshal(data, &doc) != nil {
		return ""
	}
	return doc.Sheet
}

// pruneSheets removes the sheets of one kind that are not kept. The one the
// replaced document named is kept for a unit that has read that document and
// not yet its picture. Failures are ignored: a leftover costs only space.
func pruneSheets(dir, base string, keep ...string) {
	ext := filepath.Ext(base)
	old, _ := filepath.Glob(filepath.Join(dir, strings.TrimSuffix(base, ext)+"-*"+ext))
	for _, path := range append(old, filepath.Join(dir, base)) {
		if !slices.Contains(keep, filepath.Base(path)) {
			_ = os.Remove(path)
		}
	}
}

// readSheet reads the picture a document describes.
func readSheet(dir, base, sheet string) ([]byte, error) {
	if sheet == "" {
		sheet = base
	}
	return os.ReadFile(filepath.Join(dir, filepath.Base(sheet)))
}

// LoadAtlas reads an atlas written by Save. A table from an older layout is
// rejected so the caller rebuilds it. An entry without the item sheet or the
// entity models loads with ItemsErr or EntitiesErr set: the caller rebuilds
// it, but can still fall back to it.
func LoadAtlas(dir string) (*Atlas, error) {
	table, err := os.ReadFile(filepath.Join(dir, atlasTableFile))
	if err != nil {
		return nil, err
	}
	var stored storedTable
	if err := json.Unmarshal(table, &stored); err != nil {
		return nil, fmt.Errorf("atlas: decode table: %w", err)
	}
	t := stored.Table
	if t.Version != tableVersion {
		return nil, fmt.Errorf("atlas: cached table version %d, want %d", t.Version, tableVersion)
	}
	img, err := readSheet(dir, atlasPNGFile, stored.Sheet)
	if err != nil {
		return nil, err
	}
	a := &Atlas{png: img, table: t}
	a.itemPNG, a.items, a.itemsErr = loadItems(dir)
	var extras int
	a.entPNG, a.entities, extras, a.entitiesErr = loadEntities(dir)
	// A table from before armour still draws every model, so it is served
	// while the current one is rebuilt.
	a.entitiesOld = a.entitiesErr == nil && (a.entities.Version < entityTableVersion || extras < entityExtras)
	if a.entitiesErr != nil {
		_, err := os.Stat(filepath.Join(dir, entFailedFile))
		a.entitiesFailed = err == nil
	}
	return a, nil
}

func loadEntities(dir string) ([]byte, EntityTable, int, error) {
	doc, err := os.ReadFile(filepath.Join(dir, entTableFile))
	if err != nil {
		return nil, EntityTable{}, 0, fmt.Errorf("atlas: no cached entity sheet: %w", err)
	}
	var stored storedEntities
	if err := json.Unmarshal(doc, &stored); err != nil {
		return nil, EntityTable{}, 0, fmt.Errorf("atlas: decode entities: %w", err)
	}
	t := stored.EntityTable
	if t.Version < 1 || t.Version > entityTableVersion {
		return nil, EntityTable{}, 0, fmt.Errorf("atlas: cached entity table version %d, want %d", t.Version, entityTableVersion)
	}
	img, err := readSheet(dir, entPNGFile, stored.Sheet)
	if err != nil {
		return nil, EntityTable{}, 0, fmt.Errorf("atlas: no cached entity sheet: %w", err)
	}
	return img, t, stored.Extras, nil
}

func loadItems(dir string) ([]byte, ItemTable, error) {
	doc, err := os.ReadFile(filepath.Join(dir, itemsTableFile))
	if err != nil {
		return nil, ItemTable{}, fmt.Errorf("atlas: no cached item sheet: %w", err)
	}
	var stored storedItems
	if err := json.Unmarshal(doc, &stored); err != nil {
		return nil, ItemTable{}, fmt.Errorf("atlas: decode items: %w", err)
	}
	items := stored.ItemTable
	img, err := readSheet(dir, itemsPNGFile, stored.Sheet)
	if err != nil {
		return nil, ItemTable{}, fmt.Errorf("atlas: no cached item sheet: %w", err)
	}
	return img, items, nil
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	return os.Rename(tmp.Name(), path)
}

// Ensure returns the atlas for a server version. It serves the cached atlas
// when the index already maps the version to a tag whose atlas is current;
// otherwise it fetches the pack and builds, overwriting that tag's atlas. A
// new server version therefore rebuilds once even if its tag was built before.
//
// Only the built atlas and the version index are kept in cacheDir. The pack's
// few thousand small files go to a scratch directory under os.TempDir and are
// removed after the build: on network storage each file costs a round trip,
// which made a cold build take minutes for a download of seconds. The
// returned Pack describes the download, so its Dir is always empty.
//
// Units may share one cacheDir. Only one of them builds at a time, so the pack
// is fetched once for all. The others return the unfinished atlas they already
// have, reporting it to OnFallback, and wait only when they have none.
func Ensure(ctx context.Context, f Fetcher, serverVersion, cacheDir string, opts Options) (*Atlas, Pack, error) {
	for {
		a, pack, err := ensureOnce(ctx, f, serverVersion, cacheDir, opts)
		if !errors.Is(err, ErrBuildHeld) {
			return a, pack, err
		}
		if err := waitForBuild(ctx); err != nil {
			return nil, Pack{}, err
		}
	}
}

func ensureOnce(ctx context.Context, f Fetcher, serverVersion, cacheDir string, opts Options) (*Atlas, Pack, error) {
	a, tag, complete := cachedAtlas(cacheDir, serverVersion, opts)
	if complete {
		return a, Pack{Tag: tag}, nil
	}
	release, err := lockBuild(cacheDir)
	// A rebuild can take as long as a unit is willing to wait, so one that has
	// an atlas draws with it and takes the new one on a later attempt.
	if errors.Is(err, ErrBuildHeld) && a != nil {
		if opts.OnFallback != nil {
			opts.OnFallback(err)
		}
		return a, Pack{Tag: tag}, nil
	}
	if err != nil {
		return nil, Pack{}, err
	}
	defer release()
	// Another unit may have finished while this one waited for the lock.
	if a, tag, complete = cachedAtlas(cacheDir, serverVersion, opts); complete {
		return a, Pack{Tag: tag}, nil
	}
	// A cached atlas that lacks only its item sheet or entity models is
	// rebuilt, but kept to fall back on: losing the fetch should not also
	// lose the terrain.
	built, pack, err := build(ctx, f, serverVersion, cacheDir, opts)
	if err != nil && a != nil {
		if opts.OnFallback != nil {
			opts.OnFallback(err)
		}
		return a, Pack{Tag: tag}, nil
	}
	return built, pack, err
}

// cachedAtlas reads the cache entry for a server version. When complete is
// false, a non-nil atlas is an entry that is current but unfinished.
func cachedAtlas(cacheDir, serverVersion string, opts Options) (a *Atlas, tag string, complete bool) {
	tag, ok := readIndex(cacheDir)[serverVersion]
	if !ok {
		return nil, "", false
	}
	a, err := LoadAtlas(filepath.Join(cacheDir, tag, atlasSubdir))
	if err != nil || a.table.TileSize != opts.tileSize() {
		return nil, "", false
	}
	return a, tag, a.Complete()
}

func build(ctx context.Context, f Fetcher, serverVersion, cacheDir string, opts Options) (*Atlas, Pack, error) {
	scratch, err := os.MkdirTemp("", "crew-atlas-")
	if err != nil {
		return nil, Pack{}, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	pack, err := f.Fetch(ctx, serverVersion, scratch)
	if err != nil {
		return nil, Pack{}, err
	}
	packDir := pack.Dir
	pack.Dir = ""
	a, err := BuildWithOptions(packDir, opts)
	if err != nil {
		return nil, pack, err
	}
	if err := a.Save(filepath.Join(cacheDir, pack.Tag, atlasSubdir)); err != nil {
		return nil, pack, err
	}
	if err := writeIndex(cacheDir, serverVersion, pack.Tag); err != nil {
		return nil, pack, err
	}
	return a, pack, nil
}
