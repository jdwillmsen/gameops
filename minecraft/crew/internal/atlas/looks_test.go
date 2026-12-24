package atlas

import (
	"image"
	"testing"
)

func TestLookPlacesEachChoiceAndSkipsWhatDoesNotFit(t *testing.T) {
	side := func(w, h int) *image.NRGBA { return image.NewNRGBA(image.Rect(0, 0, w, h)) }
	eb := &entityBuilder{imgs: map[string]*image.NRGBA{
		"textures/a": side(64, 32), "textures/b": side(64, 32), "textures/big": side(128, 64),
	}}
	def := entityDef{id: "minecraft:fox", textures: orderedStrings{
		keys: []string{"red", "arctic"},
		vals: map[string]string{"red": "textures/a", "arctic": "textures/b"},
	}}
	l := eb.look(def)
	if l == nil || l.Size != [2]float32{64, 32} || len(l.Picks) != 1 {
		t.Fatalf("look = %+v", l)
	}
	used := map[string]*image.NRGBA{}
	l.use(used, eb.imgs)
	if len(used) != 2 {
		t.Fatalf("used %d textures", len(used))
	}
	l.place(placement{x: 10, y: 20}, map[string]placement{"textures/a": {x: 10, y: 20}, "textures/b": {x: 74, y: 20}})
	at := l.Picks[0].At
	if l.Base != [2]float32{10, 20} || len(at) != 2 || *at[1] != [2]float32{74, 20} {
		t.Fatalf("base %v at %v", l.Base, at)
	}

	def.textures.vals["arctic"] = "textures/big"
	l = eb.look(def)
	if l == nil || l.Picks[0].tex[1] != "" {
		t.Fatalf("a texture of another size was kept: %+v", l)
	}
	if eb.look(entityDef{id: "minecraft:cow", textures: def.textures}) != nil {
		t.Fatal("a mob with no rule got a look")
	}
}

func TestLookTexturesAreDownloaded(t *testing.T) {
	def := entityDef{id: "minecraft:mooshroom", textures: orderedStrings{
		keys: []string{"default", "brown"},
		vals: map[string]string{"default": "textures/red", "brown": "textures/brown"},
	}}
	got := def.lookTextures()
	if len(got) != 2 || got[0] != "textures/red" || got[1] != "textures/brown" {
		t.Fatalf("lookTextures = %v", got)
	}
}

func TestUprightHatBrimIsLaidFlat(t *testing.T) {
	bones := []Bone{
		{Name: "brim", Cubes: []Cube{{Size: [3]float32{16, 16, 1}}}},
		{Name: "brim", Bind: []float32{90, 0, 0}, Cubes: []Cube{{Size: [3]float32{16, 16, 1}}}},
		{Name: "head", Cubes: []Cube{{Size: [3]float32{8, 10, 8}}}},
	}
	layBrims(bones)
	if bones[0].Bind == nil || bones[0].Bind[0] != -90 || bones[1].Bind[0] != 90 || bones[2].Bind != nil {
		t.Fatalf("bones = %+v", bones)
	}
}
