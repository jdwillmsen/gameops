package act

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestASteeredUnitStopsShortOfTheEndsWaysOut(t *testing.T) {
	for _, exit := range []string{"end_portal", "end_gateway"} {
		names := namedBlocks{}
		for x := int32(-1); x <= 1; x++ {
			names[protocol.BlockPos{x, 0, 3}] = exit
		}
		a, _ := newAct(flat(), Pose{Feet: mgl32.Vec3{0.5, 0, 0.5}})
		a.SetCorrectionDiagnostics(nil, names)
		for range 40 {
			if err := a.Tick(Input{Forward: 1, Sprint: true}); err != nil {
				t.Fatal(err)
			}
		}
		if z := a.Pose().Feet.Z(); z+halfWidth >= 3 || z < 1 {
			t.Errorf("%s: unit is at z %.2f, want just short of the block at z 3", exit, z)
		}
	}
}
