package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The seed can be eaten after it was fetched and before the grass over a bed is
// cleared for it, and grass left there stops the hoe.
func TestBuildInSurvivalFetchesSeedEatenBeforeTheGrassIsCleared(t *testing.T) {
	for _, spare := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		first, grassed := protocol.BlockPos{5, 1, 5}, protocol.BlockPos{7, 1, 5}
		carrot := itemID(t, "carrot")
		load := slotStack{carrot, 2, 603}
		s.lay([]BuildCell{
			{Pos: first, Block: "farmland"}, {Pos: above(first), Block: "carrots"},
			{Pos: grassed, Block: "farmland"}, {Pos: above(grassed), Block: "carrots"},
		}, slotStack{idDirt, 1, 601}, slotStack{idHoe, 1, 602}, load)
		s.w[grassed], s.w[above(grassed)] = "grass_block", "short_grass"
		eaten := false
		s.after = func(at protocol.BlockPos) {
			if !eaten && at == above(first) {
				eaten = true
				if spare {
					s.r.chestFor(s.chest)[26] = slotStack{carrot, 4, 700}
				}
				tick := s.r.onTick
				s.r.onTick = func() {
					tick()
					s.takeAll(carrot)
					s.r.onTick = tick
				}
			}
		}
		rep := s.run(t)
		if spare {
			if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total {
				t.Errorf("more in the chest: wrong %v, report %+v", wrong, rep)
			}
		} else if s.w[above(grassed)] != "short_grass" || rep.Cleared != 0 || rep.Lacking["carrot"] == 0 {
			t.Errorf("none in the chest: %s, report %+v", s.w[above(grassed)], rep)
		}
	}
}

// A hungry unit eats its planting stock. It fetches more for as long as the
// chest has any, and the build ends when it has none.
func TestBuildInSurvivalFetchesWhatAHungryUnitAte(t *testing.T) {
	for _, spares := range []int{0, 10} {
		s := newTillSite(t, "carrot_field", 0)
		carrot := itemID(t, "carrot")
		if spares > 0 {
			s.r.chestFor(s.chest)[26] = slotStack{carrot, spares, 700}
		}
		eaten, tick := 0, s.r.onTick
		s.r.onTick = func() {
			tick()
			// A meal takes the unit off the build, which shuts the chest.
			if open, _, _ := s.r.Container(); open || eaten >= 6 || s.count("carrots") < eaten*5+3 {
				return
			}
			for slot, held := range s.r.inv {
				if held.item == carrot && held.count > 0 {
					eaten++
					if held.count == 1 {
						s.r.give(slot, 0, 0)
					} else {
						s.r.give(slot, carrot, held.count-1)
					}
					return
				}
			}
		}
		rep := s.run(t)
		short := max(6-spares, 0)
		if eaten != 6 || s.count("carrots") != 42-short || rep.Lacking["carrot"] != short {
			t.Errorf("%d spares: %d eaten, %d planted, report %+v", spares, eaten, s.count("carrots"), rep)
		}
	}
}
