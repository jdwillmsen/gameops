package camera

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The page's reader of the block entity frame is checked against a frame this
// package encodes, so the two layouts cannot drift apart.
func TestBlockEntityPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	sign, _ := blockEntityOf(signData("<b>not bold</b>\n界"))
	banner, _ := blockEntityOf(map[string]any{"id": "Banner", "Base": int32(15), "Patterns": []any{map[string]any{"Pattern": "cre", "Color": int32(1)}}})
	head, _ := blockEntityOf(map[string]any{"id": "Skull", "SkullType": byte(3), "Rotation": float32(90)})
	frame := encodeBlockEntities([3]int32{-1, 4, 2}, map[uint16]blockEntity{1: sign, 2: banner, 300: head})

	page, _ := filepath.Abs("web/blockent.js")
	cmd := exec.Command(node, "--test", "testdata/blockent.test.mjs")
	cmd.Env = append(os.Environ(), "BLOCKENT_JS="+page, "FRAME="+base64.StdEncoding.EncodeToString(frame))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("block entity page tests failed: %v\n%s", err, out)
	}
}
