package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// standingWheat is a finished wheat field with a creative unit that can use a
// hoe on it, over a hollow under its beds if asked. It returns a bed beside the
// channel.
func standingWheat(t *testing.T, hollow bool) (*farmSite, []BuildCell, protocol.BlockPos) {
	t.Helper()
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	water := map[protocol.BlockPos]bool{}
	for _, c := range cells {
		s.w[c.Pos] = c.Block
		switch c.Block {
		case "torch":
			s.cw.states[c.Pos] = c.States
		case "water":
			water[c.Pos] = true
			s.cw.states[c.Pos] = map[string]any{"liquid_depth": int32(0)}
		}
	}
	var beside []protocol.BlockPos
	for _, bed := range bedCells(cells) {
		if hollow {
			s.w[below(bed)] = "air"
		}
		if water[protocol.BlockPos{bed.X() + 1, bed.Y(), bed.Z()}] {
			beside = append(beside, bed)
		}
	}
	return s, cells, beside[3]
}

// opened says whether the bed was ever missing, which is all it takes for the
// water to run into its cell, and down where there is nothing under it.
func (s *farmSite) opened(bed protocol.BlockPos) *bool {
	open := new(bool)
	s.r.onTick = func() { *open = *open || s.w[bed] == "air" }
	return open
}

func TestBuildTillsADriedBedThatHoldsItsWater(t *testing.T) {
	for name, hollow := range map[string]bool{"solid ground": false, "a hollow": true} {
		for _, over := range []string{"air", "short_grass"} {
			t.Run(name+" under "+over, func(t *testing.T) {
				s, cells, bed := standingWheat(t, hollow)
				s.w[bed], s.w[above(bed)] = "dirt", over
				open := s.opened(bed)
				rep := s.build(t, cells)
				wantCleared := 0
				if over != "air" {
					wantCleared = 1
				}
				if wrong := s.wrong(cells); *open || len(wrong) > 0 || rep.Cleared != wantCleared || rep.Placed != 2 {
					t.Fatalf("opened %v, wrong %v, report %+v", *open, wrong, rep)
				}
			})
		}
	}
}

func TestBuildTillsABedThatDriesOnceTheWaterIsIn(t *testing.T) {
	cells := farmCells(t, "wheat_field", 0)
	s := newFarmSite(t, cells)
	bed := bedCells(cells)[2]
	poured, open := false, false
	s.after = func(at protocol.BlockPos) {
		if !poured && s.w[at] == "water" {
			poured = true
			s.w[bed] = "dirt"
		}
	}
	s.r.onTick = func() { open = open || poured && s.w[bed] == "air" }
	rep := s.build(t, cells)
	if wrong := s.wrong(cells); !poured || open || len(wrong) > 0 || rep.Cleared != 0 || rep.Placed != rep.Total {
		t.Fatalf("opened %v, wrong %v, report %+v", open, wrong, rep)
	}
}

// A hoe the server turns down costs the bed, not the wall it is.
func TestBuildLeavesADriedBedTheHoeCannotTill(t *testing.T) {
	s, cells, bed := standingWheat(t, true)
	s.w[bed], s.w[above(bed)] = "dirt", "air"
	next := s.r.onWrite
	s.r.onWrite = func(pk packet.Packet) bool {
		if p, ok := pk.(*packet.InventoryTransaction); ok {
			if u, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok && u.HeldItem.Stack.NetworkID == idHoe {
				return true
			}
		}
		return next(pk)
	}
	open := s.opened(bed)
	rep := s.build(t, cells)
	if *open || s.w[bed] != "dirt" || rep.Cleared != 0 || rep.SkippedState["farmland"] != 1 {
		t.Fatalf("opened %v, bed %s, report %+v", *open, s.w[bed], rep)
	}
}

// A unit that loses creative mode with no chest has no hoe and no way to one.
// Spinning without a tick would hold the runner past any cancel.
func TestBuildEndsWhenCreativeModeGoesOverADriedBed(t *testing.T) {
	s, cells, bed := standingWheat(t, false)
	s.w[bed], s.w[above(bed)] = "dirt", "air"
	asked, spun := 0, false
	self := func() belief.Snapshot {
		snap := s.r.self()
		if asked++; asked > 1000 {
			// Gives the loop its way out, so that a failure is not a hang.
			spun, snap.Creative = true, true
		}
		return snap
	}
	b := NewBuild(s.cw, self, BuildSpec{Cells: cells}, WithScaffold(record(t)))
	s.r.onTick = func() {
		asked = 0
		if b.stage != bsPlan && b.cell().Pos == bed {
			s.r.tracker.Apply(&packet.UpdatePlayerGameType{GameType: 0, PlayerUniqueID: 5})
		}
	}
	if st, err := s.r.run(b, 4000); spun || st != Failed {
		t.Fatalf("spun %v, %v, %v", spun, st, err)
	}
}


func TestOnlyThePlansWaterAtASideHoldsABed(t *testing.T) {
	at := protocol.BlockPos{6, 1, 6}
	for _, side := range [][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		n := protocol.BlockPos{at.X() + side[0], at.Y(), at.Z() + side[1]}
		for _, c := range []struct {
			planned, stands string
			want            bool
		}{
			{"water", "water", true},
			{"water", "flowing_water", true},
			{"water", "air", false},
			{"oak_log", "water", false},
		} {
			w := flatWorld(14)
			w[n] = c.stands
			b := NewBuild(w, nil, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "farmland"}, {Pos: n, Block: c.planned}}})
			if got := b.besideWater(at); got != c.want {
				t.Errorf("side %v, %s planned, %s there: %v", side, c.planned, c.stands, got)
			}
		}
	}
}
