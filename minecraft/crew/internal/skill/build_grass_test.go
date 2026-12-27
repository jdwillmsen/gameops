package skill

import (
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestOnlyPlainDirtIsRightAsGrass(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	for _, tc := range []struct {
		want, found string
		right       bool
	}{
		{"dirt", "grass_block", true},
		{"grass_block", "dirt", false},
		{"farmland", "grass_block", false},
		{"farmland", "dirt", false},
		{"coarse_dirt", "grass_block", false},
	} {
		w := flatWorld(14)
		w[at] = tc.found
		b := NewBuild(w, nil, BuildSpec{})
		if got := b.matches(BuildCell{Pos: at, Block: tc.want}); got != tc.right {
			t.Errorf("%s planned, %s found: %v", tc.want, tc.found, got)
		}
	}
}

func dirtCells(cells []BuildCell) []protocol.BlockPos {
	var out []protocol.BlockPos
	for _, c := range cells {
		if c.Block == "dirt" {
			out = append(out, c.Pos)
		}
	}
	return out
}

// grassSite is the sugar cane farm as a unit of each kind builds it.
func grassSite(t *testing.T, survival bool) (*farmSite, []BuildCell, func() BuildReport) {
	t.Helper()
	if survival {
		s := newTillSite(t, "sugar_cane", 0)
		return s.farmSite, s.cells, func() BuildReport { return s.run(t) }
	}
	cells := farmCells(t, "sugar_cane", 0)
	s := newFarmSite(t, cells)
	return s, cells, func() BuildReport { return s.build(t, cells) }
}

func TestBuildAgainLeavesDirtThatGrassedOver(t *testing.T) {
	for name, survival := range map[string]bool{"creative": false, "survival": true} {
		t.Run(name, func(t *testing.T) {
			s, cells, run := grassSite(t, survival)
			first := run()
			dirt := dirtCells(cells)
			if len(dirt) == 0 {
				t.Fatal("the farm has no dirt")
			}
			for _, p := range dirt {
				s.w[p] = "grass_block"
			}
			// The first run took all the dirt listed, so asking for more fails.
			breaks, placed, held := s.r.breaks, len(s.order), s.r.inv
			rep := run()
			if rep.Cleared != 0 || rep.Placed != 0 || len(rep.Lacking) != 0 || rep.AlreadyCorrect != first.Placed+first.AlreadyCorrect {
				t.Fatalf("first %+v, again %+v", first, rep)
			}
			if s.r.breaks != breaks || len(s.order) != placed || s.r.inv != held {
				t.Fatalf("broke %d, placed %d", s.r.breaks-breaks, len(s.order)-placed)
			}
		})
	}
}

func TestBuildCountsDirtThatGrassesOverAsItGoesIn(t *testing.T) {
	for name, survival := range map[string]bool{"creative": false, "survival": true} {
		t.Run(name, func(t *testing.T) {
			s, cells, run := grassSite(t, survival)
			dirt := dirtCells(cells)
			s.after = func(at protocol.BlockPos) {
				if s.w[at] == "dirt" && slices.Contains(dirt, at) {
					s.w[at] = "grass_block"
				}
			}
			rep := run()
			unplaced := 0
			for _, n := range rep.SkippedItem {
				unplaced += n
			}
			if rep.Cleared != 0 || rep.Placed+rep.AlreadyCorrect+unplaced != rep.Total {
				t.Fatalf("report %+v", rep)
			}
		})
	}
}

func TestBuildCountsDirtClickedOnAChestThatGrassesOver(t *testing.T) {
	w := flatWorld(14)
	w[protocol.BlockPos{8, 2, 9}] = "chest"
	at := protocol.BlockPos{9, 2, 9}
	w[at] = "air"
	r := newRig(t, w, feetAt(9, 1, 7))
	r.give(0, itemID(t, "dirt"), 5)
	clicks := 0
	r.onPlaced = func(*protocol.UseItemTransactionData, protocol.BlockPos, float32) {
		clicks++
		w[at] = "grass_block"
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: at, Block: "dirt"}}})
	if st, err := r.run(b, 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if rep := b.Report(); rep.Placed != 1 || rep.Cleared != 0 || clicks != 1 {
		t.Errorf("clicks %d, report %+v", clicks, rep)
	}
}

func TestRepairDoesNotCountDirtThatGrassedOverAsPutRight(t *testing.T) {
	at := protocol.BlockPos{6, 1, 5}
	w := flatWorld(14)
	r, cw := clickRig(t, w)
	placed := r.onPlaced
	r.onPlaced = func(u *protocol.UseItemTransactionData, p protocol.BlockPos, yaw float32) {
		placed(u, p, yaw)
		w[at] = "grass_block"
	}
	sk := NewRepair(cw, r.self, RepairSpec{Plan: planOf(t, "fill 6 1 5 6 1 5 dirt"), Area: areaOf(6, 1, 5, 6, 1, 5)}).(*Repair)
	r.run(sk, 4000)
	if text, _ := sk.Report(); w[at] != "grass_block" || sk.changed != 0 {
		t.Errorf("%d changed: %s", sk.changed, text)
	}
}
