package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// clickWorld reads states back as the server would derive them from the click:
// a log's axis from the clicked face and a stair's facing from the look.
type clickWorld struct {
	simWorld
	states map[protocol.BlockPos]map[string]any
}

func (c clickWorld) State(p protocol.BlockPos) (string, map[string]any, bool) {
	n, known := c.Block(p)
	return n, c.states[p], known
}

func clickRig(t *testing.T, w simWorld) (*rig, clickWorld) {
	t.Helper()
	cw := clickWorld{w, map[protocol.BlockPos]map[string]any{}}
	r := creativeRig(t, w, 1, 1, 1)
	r.goCreative()
	r.onPlaced = func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32) {
		switch w[at] {
		case "purpur_pillar":
			cw.states[at] = map[string]any{"pillar_axis": []string{"y", "y", "z", "z", "x", "x"}[u.BlockFace]}
		case "oak_stairs":
			facing := map[float32]int32{270: 0, 90: 1, 0: 2, 180: 3}[yaw]
			cw.states[at] = map[string]any{"weirdo_direction": facing, "upside_down_bit": uint8(0)}
		}
	}
	return r, cw
}

func TestBuildPlacesStatefulBlocksByTheirRecipes(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	w[protocol.BlockPos{5, 1, 5}] = "stone"
	r, cw := clickRig(t, w)
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{
		{Pos: protocol.BlockPos{6, 1, 5}, Block: "purpur_pillar", States: map[string]any{"pillar_axis": "x"}},
		{Pos: protocol.BlockPos{8, 1, 8}, Block: "oak_stairs", States: map[string]any{"weirdo_direction": int32(1), "upside_down_bit": false}},
	}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 2 {
		t.Errorf("report %+v, states %v", rep, cw.states)
	}
}

// A log on its side needs the block beside it; with none, the cell is left out
// rather than failing the stamp.
func TestBuildSkipsARecipeWithNothingToClick(t *testing.T) {
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{
		{Pos: protocol.BlockPos{6, 1, 5}, Block: "purpur_pillar", States: map[string]any{"pillar_axis": "x"}},
		{Pos: protocol.BlockPos{8, 1, 8}, Block: "oak_planks"},
	}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("%v, %v", st, err)
	}
	if rep := b.Report(); rep.SkippedState["purpur_pillar"] != 1 || rep.Placed != 1 {
		t.Errorf("report %+v", rep)
	}
}
