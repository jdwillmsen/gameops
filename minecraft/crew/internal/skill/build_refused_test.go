package skill

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// refusing keeps placements into a cell from the server, which answers nothing
// when something stands there: the next cells[at] of them, or every one when
// that is negative. It returns the clicks sent at each of those cells.
func refusing(r *rig, cells map[protocol.BlockPos]int) map[protocol.BlockPos]int {
	clicks := map[protocol.BlockPos]int{}
	next := r.onWrite
	r.onWrite = func(pk packet.Packet) bool {
		if at, ok := placesInto(pk); ok {
			if n, watched := cells[at]; watched {
				clicks[at]++
				if n != 0 {
					cells[at] = n - 1
					return true
				}
			}
		}
		return next != nil && next(pk)
	}
	return clicks
}

func placesInto(pk packet.Packet) (protocol.BlockPos, bool) {
	tx, ok := pk.(*packet.InventoryTransaction)
	if !ok {
		return protocol.BlockPos{}, false
	}
	u, ok := tx.TransactionData.(*protocol.UseItemTransactionData)
	if !ok {
		return protocol.BlockPos{}, false
	}
	for _, side := range faces {
		if side.face == u.BlockFace {
			at := u.BlockPosition
			return protocol.BlockPos{at.X() + side.off[0], at.Y() + side.off[1], at.Z() + side.off[2]}, true
		}
	}
	return protocol.BlockPos{}, false
}

func planks(cells ...protocol.BlockPos) []BuildCell {
	var out []BuildCell
	for _, c := range cells {
		out = append(out, BuildCell{Pos: c, Block: "oak_planks"})
	}
	return out
}

func wantBlocked(t *testing.T, st Status, err error, said string) {
	t.Helper()
	if st != Failed || err == nil || !strings.Contains(err.Error(), said) || !strings.Contains(err.Error(), "may be standing in the cell") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestBuildPutsOffACellTheServerWouldNotFill(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{6, 1, 6}
	clicks := refusing(r, map[protocol.BlockPos]int{at: 6})
	var order []protocol.BlockPos
	r.onPlaced = func(_ *protocol.UseItemTransactionData, p protocol.BlockPos, _ float32) { order = append(order, p) }
	b := NewBuild(w, r.self, BuildSpec{Cells: stamp(5, 1, 5)})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 13 || rep.AlreadyCorrect != 0 || clicks[at] != 7 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
	if len(order) != 13 || order[12] != at {
		t.Errorf("the refused cell did not wait for the others: %v", order)
	}
}

func TestBuildGivesUpACellThatStaysBlocked(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{6, 1, 6}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	b := NewBuild(w, r.self, BuildSpec{Cells: stamp(5, 1, 5)})
	st, err := r.run(b, 4000)
	wantBlocked(t, st, err, "did not confirm")
	if rep := b.Report(); rep.Placed != 12 {
		t.Errorf("report %+v", rep)
	}
	// About half a minute of asking, at two clicks a try.
	if clicks[at] < 8 || clicks[at] > 16 || r.ticks > 1500 {
		t.Errorf("%d clicks in %d ticks", clicks[at], r.ticks)
	}
}

func TestBuildWaitsOutARefusalOnItsLastCell(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	at := protocol.BlockPos{7, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: 4})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(protocol.BlockPos{5, 1, 5}, protocol.BlockPos{6, 1, 5}, at)})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 3 || clicks[at] != 5 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}

// Cells that would each be waited out in the end still add up.
func TestBuildBoundsWhatRefusedCellsCostInAll(t *testing.T) {
	t.Parallel()
	w := flatWorld(22)
	r := creativeRig(t, w, 1, 1, 1)
	var cells []protocol.BlockPos
	refused := map[protocol.BlockPos]int{}
	for x := int32(5); x < 10; x++ {
		for z := int32(5); z < 10; z++ {
			at := protocol.BlockPos{x, 1, z}
			cells, refused[at] = append(cells, at), 8
		}
	}
	refusing(r, refused)
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(cells...)})
	st, err := r.run(b, 20000)
	wantBlocked(t, st, err, "did not confirm")
	if rep := b.Report(); rep.Placed == 0 || rep.Placed == len(cells) || r.ticks > 9000 {
		t.Errorf("report %+v after %d ticks", rep, r.ticks)
	}
}

func TestBuildPoursWaterBesideACellPutOff(t *testing.T) {
	t.Parallel()
	water := protocol.BlockPos{6, 1, 6}
	var cells []BuildCell
	for z := int32(5); z <= 7; z++ {
		for x := int32(5); x <= 7; x++ {
			if at := (protocol.BlockPos{x, 1, z}); at != water {
				cells = append(cells, BuildCell{Pos: at, Block: "dirt"})
			}
		}
	}
	cells = append(cells, BuildCell{Pos: water, Block: "water"})
	s := newFarmSite(t, cells)
	refusing(s.r, map[protocol.BlockPos]int{{6, 1, 5}: 2})
	rep := s.build(t, cells)
	if rep.Placed != 9 || rep.Uncontained != 0 || s.w[water] != "water" {
		t.Errorf("report %+v, the water cell is %q", rep, s.w[water])
	}
}

// Glass listed before the block under it has spent its wait for a support by
// the time that block is refused.
func TestBuildHoldsACellBehindTheRefusedOneItLeansOn(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r := creativeRig(t, w, 1, 1, 1)
	under := protocol.BlockPos{8, 1, 8}
	refusing(r, map[protocol.BlockPos]int{under: 4})
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{
		{Pos: protocol.BlockPos{8, 2, 8}, Block: "glass"},
		{Pos: under, Block: "oak_planks"},
	}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 2 {
		t.Errorf("report %+v", rep)
	}
}

// Two refused cells whose support is then taken away lean on each other.
func TestBuildDoesNotLetTwoCellsWaitForEachOther(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	below := []protocol.BlockPos{{6, 1, 5}, {7, 1, 5}}
	for _, p := range below {
		w[p] = "stone"
	}
	r := creativeRig(t, w, 1, 1, 1)
	a, c := protocol.BlockPos{6, 2, 5}, protocol.BlockPos{7, 2, 5}
	refusing(r, map[protocol.BlockPos]int{a: -1, c: -1})
	b := NewBuild(w, r.self, BuildSpec{Cells: planks(a, c)})
	r.onTick = func() {
		if b.refused[0] > 0 && b.refused[1] > 0 {
			w[below[0]], w[below[1]] = "air", "air"
		}
	}
	if st, err := r.run(b, 4000); st != Failed || err == nil || !strings.Contains(err.Error(), "no solid neighbour") {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func stairsAt(at protocol.BlockPos) BuildCell {
	return BuildCell{Pos: at, Block: "oak_stairs", States: map[string]any{"weirdo_direction": int32(1), "upside_down_bit": false}}
}

func TestBuildWaitsOutARefusedRecipeClick(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	at := protocol.BlockPos{8, 1, 8}
	clicks := refusing(r, map[protocol.BlockPos]int{at: 2})
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{stairsAt(at)}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 1 || clicks[at] != 3 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}

func TestBuildGivesUpARecipeCellThatStaysBlocked(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	at := protocol.BlockPos{8, 1, 8}
	other := protocol.BlockPos{5, 1, 5}
	clicks := refusing(r, map[protocol.BlockPos]int{at: -1})
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{stairsAt(at), stairsAt(other)}})
	st, err := r.run(b, 4000)
	wantBlocked(t, st, err, "did not place the block")
	if rep := b.Report(); rep.Placed != 1 || clicks[at] < 4 || clicks[at] > 8 || r.ticks > 1500 {
		t.Errorf("report %+v, %d clicks in %d ticks", rep, clicks[at], r.ticks)
	}
}

// A block that went in under another name is not something in the way.
func TestBuildDoesNotWaitOnACellThatTookAnotherBlock(t *testing.T) {
	t.Parallel()
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	r.alsoPlaces = map[int32]string{extraBlocks["oak_stairs"]: "stone"}
	at := protocol.BlockPos{8, 1, 8}
	clicks := refusing(r, map[protocol.BlockPos]int{at: 0})
	b := NewBuild(cw, r.self, BuildSpec{Cells: []BuildCell{stairsAt(at)}})
	st, err := r.run(b, 4000)
	if st != Failed || err == nil || err.Error() != "placing oak_stairs: the server did not place the block" {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Cleared != 0 || clicks[at] != 1 {
		t.Errorf("report %+v, %d clicks", rep, clicks[at])
	}
}
