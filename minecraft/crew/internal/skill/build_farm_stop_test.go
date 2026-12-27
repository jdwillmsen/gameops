package skill

import (
	"context"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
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

func (s *tillSite) start(j *scaffold.Journal) *Build {
	chest := s.chest
	return NewBuild(s.cw, s.r.self, BuildSpec{Cells: s.cells, Materials: &chest}, WithScaffold(j))
}

// stepUntil runs b up to the point a fight, a meal or a cancel takes the unit.
func (s *tillSite) stepUntil(t *testing.T, b *Build, cond func() bool) {
	t.Helper()
	for range 120000 {
		if cond() {
			return
		}
		if st, err := b.Step(context.Background(), s.r); st != Running {
			t.Fatalf("the build ended first: %v, %v, %+v", st, err, b.Report())
		}
	}
	t.Fatal("never got there")
}

func (s *tillSite) finishBuild(t *testing.T, b *Build) BuildReport {
	t.Helper()
	if st, err := s.r.run(b, 120000); st != Done || err != nil {
		t.Fatalf("%v, %v, %+v", st, err, b.Report())
	}
	return b.Report()
}

func (s *tillSite) chestOpen() bool {
	open, _, _ := s.r.Container()
	return open
}

// A build that was cancelled, or lost with its session, leaves what it emptied
// on the unit. The next one takes it back, and never a bucket the unit came
// with.
func TestBuildInSurvivalGivesBackWhatAStoppedBuildEmptied(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  int
		stop bool
	}{{"cancelled", 0, true}, {"session lost", 0, false}, {"cancelled with its own", 1, true}, {"session lost with its own", 1, false}} {
		s := newTillSite(t, "wheat_field", 0)
		if tc.own > 0 {
			s.r.give(35, idBucket, tc.own)
		}
		j := record(t)
		b := s.start(j)
		s.stepUntil(t, b, func() bool { return !s.chestOpen() && s.r.have("bucket") > tc.own })
		if tc.stop {
			b.Stop(s.r)
		}
		s.finishBuild(t, s.start(j))
		if held, back := s.r.have("bucket"), s.stock(idBucket); held != tc.own || back != 7 {
			t.Errorf("%s: the unit holds %d empty buckets and the chest %d", tc.name, held, back)
		}
	}
}

func TestBuildInSurvivalKeepsABucketItCannotCallItsLastBuilds(t *testing.T) {
	for _, tc := range []struct {
		name string
		// between changes what the unit carries, and returns the record the
		// next build is given.
		between func(*tillSite, *scaffold.Journal) *scaffold.Journal
		poured  bool
		kept    int
	}{
		// Nothing outlives the process to say the bucket was not the unit's.
		{"after a restart", func(_ *tillSite, _ *scaffold.Journal) *scaffold.Journal { return record(t) }, true, 1},
		{"given one since", func(s *tillSite, j *scaffold.Journal) *scaffold.Journal {
			s.r.give(35, idBucket, 1)
			return j
		}, false, 1},
		// What went may have been the emptied one, so the unit's own stays.
		{"parted with one since", func(s *tillSite, j *scaffold.Journal) *scaffold.Journal {
			s.r.give(35, 0, 0)
			return j
		}, true, 1},
	} {
		s := newTillSite(t, "wheat_field", 0)
		if tc.name == "parted with one since" {
			s.r.give(35, idBucket, 1)
		}
		j := record(t)
		b := s.start(j)
		s.stepUntil(t, b, func() bool {
			if !tc.poured {
				return s.chestOpen()
			}
			return !s.chestOpen() && s.count("water") == 1
		})
		b.Stop(s.r)
		s.finishBuild(t, s.start(tc.between(s, j)))
		if held := s.r.have("bucket"); held != tc.kept {
			t.Errorf("%s: the unit holds %d empty buckets, want %d", tc.name, held, tc.kept)
		}
	}
}

func TestBuildInSurvivalGivesBackTheLastBucketAfterAnInterruptedReturn(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	b := s.start(record(t))
	s.stepUntil(t, b, func() bool { return s.chestOpen() && s.count("wheat") == 42 })
	b.Stop(s.r)
	b.Resume()
	s.finishBuild(t, b)
	if held, back := s.r.have("bucket"), s.stock(idBucket); held != 0 || back != 7 {
		t.Fatalf("the unit holds %d empty buckets and the chest %d", held, back)
	}
}

// wornOut is a field under planks, a hoe good for three beds carried, and
// another in the chest.
func wornOut(t *testing.T) *tillSite {
	t.Helper()
	s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
	for _, bed := range bedCells(s.cells) {
		s.w[bed] = "oak_planks"
	}
	s.wornHoe(3)
	s.r.chestFor(s.chest)[26] = slotStack{idHoe, 1, 700}
	return s
}

func TestBuildInSurvivalGoesAgainForASecondHoeItWasKeptFrom(t *testing.T) {
	for _, times := range []int{1, 2, 10} {
		s := wornOut(t)
		b := s.start(record(t))
		cut := 0
		for range times {
			// Once the trips run out the build goes on without the hoe.
			if cut == 3 {
				break
			}
			// The trip hands back the last empty bucket on its way; the cut is
			// made once it is taking things out.
			s.stepUntil(t, b, func() bool {
				_, taking := b.fetch.(*Withdraw)
				return taking && b.seekHoe && s.chestOpen() && s.stock(idHoe) == 1
			})
			b.Stop(s.r)
			b.Resume()
			cut++
			s.stepUntil(t, b, func() bool { return !s.chestOpen() })
		}
		rep := s.finishBuild(t, b)
		want := 42
		if times >= 3 {
			want = 3
		}
		if got := s.count("farmland"); got != want || rep.Cleared != want {
			t.Errorf("cut %d times: %d beds, %+v", cut, got, rep)
		}
	}
}

// A hoe whose wear cannot be read is good for one bed, and no more is broken
// for it.
func TestBuildInSurvivalCountsOneUseInAHoeItCannotRead(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0, "wooden_hoe")
	beds := bedCells(s.cells)
	for _, bed := range beds {
		s.w[bed] = "oak_planks"
	}
	s.wornHoe(1)
	worn := instance(s.r.inv[0])
	worn.Stack.NBTData = map[string]any{"Damage": "worn"}
	s.r.send(&packet.InventorySlot{WindowID: 0, Slot: 0, NewItem: worn})
	s.wear = 1000
	rep := s.run(t)
	if s.count("farmland") != 1 || rep.Cleared != 1 || s.count("oak_planks") != 41 {
		t.Fatalf("%d beds, %d planks, %+v", s.count("farmland"), s.count("oak_planks"), rep)
	}
}

// A bed found already made and lost during the build is tilled again at once,
// ahead of its crop.
func TestBuildInSurvivalTillsALostBedBeforeItsCrop(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := bedCells(s.cells)[5]
	s.w[bed] = "farmland"
	s.after = func(at protocol.BlockPos) {
		if s.w[at] == "water" && s.w[bed] == "farmland" {
			s.w[bed], s.after = "dirt", nil
		}
	}
	rep := s.run(t)
	if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total {
		t.Fatalf("wrong %v, report %+v", wrong, rep)
	}
}
