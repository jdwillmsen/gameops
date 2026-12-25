package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// ItemTable is the lookup that goes with the item sheet. Rects are
// normalised like the block atlas's.
type ItemTable struct {
	TileSize int `json:"tile_size"`
	Width    int `json:"width"`
	Height   int `json:"height"`
	// Items is keyed by full item name, e.g. "minecraft:apple".
	Items map[string]Rect `json:"items"`
	// Placeholder is drawn for a name Items does not hold.
	Placeholder Rect `json:"placeholder"`
	// Cubes holds the top, side, bottom and front of each block that drops as
	// a small cube rather than a flat picture.
	Cubes map[string][4]Rect `json:"cubes,omitempty"`
}

// ItemPNG returns the encoded item sprite sheet.
func (a *Atlas) ItemPNG() []byte { return a.itemPNG }

// Items returns the item sheet's lookup table.
func (a *Atlas) Items() ItemTable { return a.items }

// EntityPNG returns the encoded entity texture sheet.
func (a *Atlas) EntityPNG() []byte { return a.entPNG }

// Entities returns the entity model table.
func (a *Atlas) Entities() EntityTable { return a.entities }

// EntitiesErr reports why the atlas has no entity models, or nil when it has
// them.
func (a *Atlas) EntitiesErr() error { return a.entitiesErr }

// ItemsErr reports why the atlas has no item sheet, or nil when it has one.
func (a *Atlas) ItemsErr() error { return a.itemsErr }

// buildItems packs one tile per distinct picture: an item's own texture where
// the pack has one, otherwise a face of the block of the same name. The
// pack's item texture index is optional so a pack without one still yields
// every block.
func buildItems(packDir string, tile int, tbl Table, blockSheet image.Image) ([]byte, ItemTable, error) {
	var index struct {
		TextureData map[string]struct {
			Textures json.RawMessage `json:"textures"`
		} `json:"texture_data"`
	}
	err := readJSON(filepath.Join(packDir, "textures", "item_texture.json"), &index)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, ItemTable{}, err
	}
	ib := &builder{
		dir:      packDir,
		keys:     make(map[string]json.RawMessage, len(index.TextureData)),
		images:   map[string]*image.NRGBA{},
		formats:  map[string]int{},
		unmapped: map[string]bool{},
	}
	for k, v := range index.TextureData {
		ib.keys[k] = v.Textures
	}

	// The tile each name draws, by a key shared between names that draw the
	// same picture so the sheet holds it once.
	type source struct {
		key string
		img *image.NRGBA
	}
	srcs := map[string]source{}
	keys := make([]string, 0, len(ib.keys))
	for k := range ib.keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if e, ok := ib.resolve(k); ok {
			srcs["minecraft:"+k] = source{"item:" + e.path, normalise(ib.images[e.path], tile)}
		}
	}

	// Many items share one key whose list is indexed by a data value that
	// modern item names no longer carry (every pickaxe under "pickaxe", every
	// bed under "bed"), so each listed picture is also offered under the item
	// name its file is named for.
	for _, k := range keys {
		for _, p := range texturePaths(ib.keys[k]) {
			for _, n := range namesForFile(path.Base(p)) {
				if _, taken := srcs["minecraft:"+n]; taken {
					continue
				}
				if _, loaded := ib.images[p]; !loaded {
					ib.images[p] = ib.loadImage(p)
				}
				if img := ib.images[p]; img != nil {
					srcs["minecraft:"+n] = source{"item:" + p, normalise(img, tile)}
				}
			}
		}
	}

	blocks := make([]string, 0, len(tbl.Blocks))
	for n := range tbl.Blocks {
		blocks = append(blocks, n)
	}
	sort.Strings(blocks)
	sb := toNRGBA(blockSheet)
	for _, n := range blocks {
		b := tbl.Blocks[n]
		if _, taken := srcs[n]; taken || b.Model == ModelNone {
			continue
		}
		img, key := faceTile(sb, tbl, b.Side, tile)
		if img == nil {
			continue
		}
		srcs[n] = source{key, img}
	}

	names := make([]string, 0, len(srcs))
	for n := range srcs {
		names = append(names, n)
	}
	sort.Strings(names)
	slot := map[string]int{}
	var tiles []*image.NRGBA
	slotOf := func(key string, img *image.NRGBA) int {
		if i, ok := slot[key]; ok {
			return i
		}
		slot[key] = len(tiles)
		tiles = append(tiles, img)
		return slot[key]
	}
	slotOf("placeholder", placeholderTile(tile))
	assigned := make(map[string]int, len(names))
	for _, n := range names {
		assigned[n] = slotOf(srcs[n].key, srcs[n].img)
	}

	// A block the pack gives no item picture, whose faces have no holes, is
	// one the game drops as a cube. Glass and leaves are cubes with holes.
	a := &Atlas{table: tbl}
	cubes := map[string][4]int{}
	for _, n := range blocks {
		b := tbl.Blocks[n]
		if b.Model != ModelCube || !strings.HasPrefix(srcs[n].key, "block:") || notWhole(n) {
			continue
		}
		holed := strings.HasSuffix(n, "glass") || strings.Contains(n, "leaves")
		faces := [4]Face{b.Up, b.Side, b.Down, b.South}
		switch n {
		case "minecraft:barrel":
			// Its table faces are those of one lying on its side.
			faces = [4]Face{b.North, b.East, b.South, b.East}
		case "minecraft:pumpkin":
			// The pack lists the carved face on it too.
			faces[3] = b.Side
		}
		var slots [4]int
		whole := true
		for i, f := range faces {
			img, key := faceTile(sb, tbl, f, tile)
			if img == nil || (!holed && !img.Opaque()) {
				whole = false
				break
			}
			if f.Tinted && (b.Tint == TintGrass || b.Tint == TintFoliage) {
				img, key = multiply(img, a.TintColor(b.Tint, DefaultTemperature, DefaultDownfall)), key+":"+b.Tint
			}
			slots[i] = slotOf(key, img)
		}
		if whole {
			cubes[n] = slots
		}
	}

	cols := int(math.Ceil(math.Sqrt(float64(len(tiles)))))
	rows := (len(tiles) + cols - 1) / cols
	width, height := cols*tile, rows*tile
	sheet := image.NewNRGBA(image.Rect(0, 0, width, height))
	rect := func(i int) Rect {
		x0, y0 := (i%cols)*tile, (i/cols)*tile
		draw.Draw(sheet, image.Rect(x0, y0, x0+tile, y0+tile), tiles[i], image.Point{}, draw.Src)
		return Rect{
			float32(x0) / float32(width), float32(y0) / float32(height),
			float32(x0+tile) / float32(width), float32(y0+tile) / float32(height),
		}
	}
	table := ItemTable{TileSize: tile, Width: width, Height: height, Items: make(map[string]Rect, len(names))}
	table.Placeholder = rect(0)
	for _, n := range names {
		table.Items[n] = rect(assigned[n])
	}
	table.Cubes = make(map[string][4]Rect, len(cubes))
	for n, s := range cubes {
		table.Cubes[n] = [4]Rect{rect(s[0]), rect(s[1]), rect(s[2]), rect(s[3])}
	}
	var enc bytes.Buffer
	if err := png.Encode(&enc, sheet); err != nil {
		return nil, ItemTable{}, err
	}
	return enc.Bytes(), table, nil
}

// notWhole reports a block that is smaller than its cell although the pack
// gives it whole, opaque faces: the table calls any unlisted shape a cube, and
// frames and heads borrow another block's texture.
func notWhole(name string) bool {
	name = strings.TrimPrefix(name, "minecraft:")
	switch name {
	case "frame", "glow_frame", "skull", "daylight_detector", "daylight_detector_inverted",
		"lectern", "stonecutter", "stonecutter_block", "dragon_egg", "chorus_plant":
		return true
	}
	for _, suffix := range []string{"_button", "_head", "_skull", "_shelf", "copper_golem_statue"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// faceTile cuts one block face out of the block sheet, or nil when the table's
// rect is not one whole tile of it.
func faceTile(sheet *image.NRGBA, tbl Table, f Face, tile int) (*image.NRGBA, string) {
	r := image.Rect(
		int(math.Round(float64(f.UV[0])*float64(tbl.Width))), int(math.Round(float64(f.UV[1])*float64(tbl.Height))),
		int(math.Round(float64(f.UV[2])*float64(tbl.Width))), int(math.Round(float64(f.UV[3])*float64(tbl.Height))),
	)
	if r.Dx() != tile || r.Dy() != tile || !r.In(sheet.Bounds()) {
		return nil, ""
	}
	img := image.NewNRGBA(image.Rect(0, 0, tile, tile))
	draw.Draw(img, img.Bounds(), sheet, r.Min, draw.Src)
	return img, "block:" + r.String()
}

func multiply(src *image.NRGBA, by color.NRGBA) *image.NRGBA {
	out := image.NewNRGBA(src.Bounds())
	for i := 0; i < len(src.Pix); i += 4 {
		for k, t := range [3]uint8{by.R, by.G, by.B} {
			out.Pix[i+k] = uint8((int(src.Pix[i+k])*int(t) + 127) / 255)
		}
		out.Pix[i+3] = src.Pix[i+3]
	}
	return out
}

// placeholderTile is a framed grey square, drawn so an item without a
// picture is still visibly an item.
func placeholderTile(tile int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, tile, tile))
	edge, fill := color.NRGBA{0x40, 0x40, 0x40, 255}, color.NRGBA{0x8b, 0x8b, 0x8b, 255}
	for y := 0; y < tile; y++ {
		for x := 0; x < tile; x++ {
			c := fill
			if x < 1 || y < 1 || x >= tile-1 || y >= tile-1 {
				c = edge
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// texturePaths lists every picture a texture spec names: a path, an object
// with a path, or a list of either.
func texturePaths(raw json.RawMessage) []string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return []string{str}
	}
	var obj struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Path != "" {
		return []string{obj.Path}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, item := range list {
		out = append(out, texturePaths(item)...)
	}
	return out
}

// namesForFile is the item names a picture's file name stands for. Files keep
// names from before the items were renamed: wood_pickaxe is wooden_pickaxe,
// gold_axe is golden_axe, bed_red is red_bed.
func namesForFile(base string) []string {
	names := []string{base}
	switch {
	case strings.HasPrefix(base, "wood_"):
		names = append(names, "wooden_"+strings.TrimPrefix(base, "wood_"))
	case strings.HasPrefix(base, "gold_"):
		names = append(names, "golden_"+strings.TrimPrefix(base, "gold_"))
	case strings.HasPrefix(base, "bed_"):
		names = append(names, strings.TrimPrefix(base, "bed_")+"_bed")
	}
	return names
}
