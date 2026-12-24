package atlas

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildKeepsEveryGrowthStageOfACrop(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	png, err := os.ReadFile("testdata/pack/textures/blocks/rock.png")
	if err != nil {
		t.Fatal(err)
	}
	write("blocks.json", []byte(`{"wheat":{"textures":"wheat"},"carrots":{"textures":"carrots"},"stone":{"textures":"wheat"}}`))
	write("textures/terrain_texture.json", []byte(`{"texture_data":{
		"wheat":{"textures":["textures/blocks/w0","textures/blocks/w1"]},
		"carrots":{"textures":["textures/blocks/w0","textures/blocks/gone"]}}}`))
	write("textures/blocks/w0.png", png)
	write("textures/blocks/w1.png", png)
	a, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	blocks := a.Table().Blocks
	if s := blocks["minecraft:wheat"].Stages; len(s) != 2 || s[0].UV == s[1].UV {
		t.Errorf("wheat stages = %v", s)
	}
	// A missing picture would shift the later stages, so none are offered.
	if s := blocks["minecraft:carrots"].Stages; s != nil {
		t.Errorf("carrots stages = %v", s)
	}
	if s := blocks["minecraft:stone"].Stages; s != nil {
		t.Errorf("only crops have stages, got %v", s)
	}
	old := &Atlas{table: Table{Version: tableVersion}, entitiesFailed: true}
	if old.Complete() {
		t.Error("a table from before the stages is not rebuilt")
	}
}
