package skin

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
)

// northMesh is a mesh of one north-facing quad and one that faces up, with
// the north one at the given texture box, v counted up from the bottom.
func northMesh(u0, v0, u1, v1 float64) string {
	return fmt.Sprintf(`"poly_mesh":{"normalized_uvs":true,"positions":[[-4,24,-4],[4,24,-4],[4,32,-4],[-4,32,-4]],`+
		`"normals":[[0,0,-1],[0,1,0]],"uvs":[[%[1]g,%[2]g],[%[3]g,%[2]g],[%[3]g,%[4]g],[%[1]g,%[4]g]],`+
		`"polys":[[[0,0,0],[1,0,1],[2,0,2],[3,0,3]],[[0,1,0],[1,1,1],[2,1,2],[3,1,3]]]}`, u0, v0, u1, v1)
}

// The boxes are the ones real clients send for a 32x64 face animation.
var (
	faceMesh = northMesh(0.25, 0.75, 0.5, 0.875)
	hatMesh  = northMesh(0.25, 0.5, 0.5, 0.625)
)

func meshHeadOf(t *testing.T, bones ...string) (HeadUV, error) {
	t.Helper()
	g, err := ParseGeometry(modelFile("geometry.face", 32, 64, bones...))
	if err != nil {
		t.Fatal(err)
	}
	return g.MeshHead("geometry.face", 32, 64)
}

func TestMeshHeadIsTheNorthPolygonCountedUpFromTheBottom(t *testing.T) {
	got, err := meshHeadOf(t, boneOf("head", faceMesh), boneOf("hat", hatMesh))
	if err != nil {
		t.Fatal(err)
	}
	want := HeadUV{Face: image.Rect(8, 8, 16, 16), Hat: image.Rect(8, 24, 16, 32)}
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestMeshHeadRefusesAMeshItDoesNotUnderstand(t *testing.T) {
	two := strings.Replace(faceMesh, `"polys":[`, `"polys":[[[0,0,0],[1,0,1],[2,0,2],[3,0,3]],`, 1)
	for name, c := range map[string]struct {
		mesh string
		want GeometryError
	}{
		"unnormalised":    {strings.Replace(faceMesh, "true", "false", 1), ErrHeadMesh},
		"two north faces": {two, ErrHeadMesh},
		"outside image":   {northMesh(0.25, 0.75, 1.5, 0.875), ErrHeadUV},
		"between pixels":  {northMesh(0.26, 0.75, 0.5, 0.875), ErrHeadUV},
		"not square":      {northMesh(0.25, 0.75, 0.75, 0.875), ErrHeadShape},
		"bad uv index":    {strings.Replace(faceMesh, "[3,0,3]", "[3,0,9]", 1), ErrHeadUV},
		"short corner":    {strings.Replace(faceMesh, "[3,0,3]", "[3]", 1), ErrHeadMesh},
		"no mesh":         {`"cubes":[]`, ErrHeadMesh},
	} {
		if _, err := meshHeadOf(t, boneOf("head", c.mesh)); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if _, err := meshHeadOf(t, boneOf("head", faceMesh), boneOf("hat", northMesh(0, 0, 0.5, 0.25))); !errors.Is(err, ErrHatUV) {
		t.Errorf("hat of another size: err = %v, want %v", err, ErrHatUV)
	}
}
