package skin

import (
	"encoding/json"
	"image"
	"math"
)

// maxFacePolys is how many polygons the head or hat of a face model may
// hold. A box has six.
const maxFacePolys = 64

// MeshHead finds the head of the model named identifier where it is drawn as
// polygons, in an image of the given size. A character-creator skin draws its
// head this way, from its face animation rather than from the skin image.
//
// Only the one layout real clients have been seen to send is read: texture
// coordinates normalised to 0..1 and counted up from the bottom of the image,
// and one upright rectangle facing north.
func (g *Geometry) MeshHead(identifier string, width, height int) (HeadUV, error) {
	var m *model
	for i := range g.models {
		if g.models[i].Description.Identifier == identifier {
			m = &g.models[i]
			break
		}
	}
	if m == nil {
		return HeadUV{}, ErrNoModel
	}
	if len(m.Bones) > maxBones {
		return HeadUV{}, ErrGeometryCount
	}
	head := part(m.Bones, "head")
	if head == nil {
		return HeadUV{}, ErrNoHead
	}
	if _, err := m.scale(width, height); err != nil {
		return HeadUV{}, err
	}
	out := HeadUV{}
	var err error
	if out.Face, err = meshNorth(head, width, height); err != nil {
		return HeadUV{}, err
	}
	if side := out.Face.Dx(); side != out.Face.Dy() || side < minHeadSide {
		return HeadUV{}, ErrHeadShape
	}
	// As for a box head, a layer that is there but cannot be read is not
	// left off.
	if hat := part(m.Bones, "hat"); hat != nil && len(hat.PolyMesh) > 0 {
		at, err := meshNorth(hat, width, height)
		if err != nil || at.Size() != out.Face.Size() {
			return HeadUV{}, ErrHatUV
		}
		out.Hat = at
	}
	return out, nil
}

// meshNorth is where the image holds the one polygon of a bone that faces
// north, in pixels.
func meshNorth(of *bone, width, height int) (image.Rectangle, error) {
	bad := func() (image.Rectangle, error) { return image.Rectangle{}, ErrHeadMesh }
	if of.Mirror || turned(of.Rotation) || len(of.PolyMesh) == 0 {
		return bad()
	}
	var mesh struct {
		Normalized bool          `json:"normalized_uvs"`
		Normals    [][]float64   `json:"normals"`
		UVs        [][]float64   `json:"uvs"`
		Polys      [][][]float64 `json:"polys"`
	}
	if err := json.Unmarshal(of.PolyMesh, &mesh); err != nil || !mesh.Normalized || len(mesh.Polys) > maxFacePolys {
		return bad()
	}
	var found image.Rectangle
	for _, poly := range mesh.Polys {
		if !facesNorth(poly, mesh.Normals) {
			continue
		}
		if !found.Empty() || len(poly) != 4 {
			return bad()
		}
		var corners [4]image.Point
		for i, c := range poly {
			uv, ok := indexed(mesh.UVs, c[2], 2)
			if !ok || uv[0] < 0 || uv[0] > 1 || uv[1] < 0 || uv[1] > 1 {
				return image.Rectangle{}, ErrHeadUV
			}
			x, y := uv[0]*float64(width), (1-uv[1])*float64(height)
			if x != math.Trunc(x) || y != math.Trunc(y) {
				return image.Rectangle{}, ErrHeadUV
			}
			corners[i] = image.Pt(int(x), int(y))
		}
		r := image.Rectangle{Min: corners[0], Max: corners[0]}
		for _, p := range corners[1:] {
			r.Min.X, r.Min.Y = min(r.Min.X, p.X), min(r.Min.Y, p.Y)
			r.Max.X, r.Max.Y = max(r.Max.X, p.X), max(r.Max.Y, p.Y)
		}
		seen := map[image.Point]bool{}
		for _, p := range corners {
			if (p.X != r.Min.X && p.X != r.Max.X) || (p.Y != r.Min.Y && p.Y != r.Max.Y) {
				return image.Rectangle{}, ErrHeadUV
			}
			seen[p] = true
		}
		if r.Empty() || len(seen) != 4 {
			return image.Rectangle{}, ErrHeadUV
		}
		found = r
	}
	if found.Empty() {
		return bad()
	}
	return found, nil
}

// facesNorth reports whether every corner of a polygon names a normal that
// points along -z.
func facesNorth(poly, normals [][]float64) bool {
	if len(poly) == 0 {
		return false
	}
	for _, c := range poly {
		if len(c) < 3 {
			return false
		}
		n, ok := indexed(normals, c[1], 3)
		if !ok || n[0] != 0 || n[1] != 0 || n[2] >= 0 {
			return false
		}
	}
	return true
}
