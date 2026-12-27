package skill

import (
	"context"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

// The seed can be eaten after it was fetched and before the grass over a bed is
// cleared for it, and grass left there stops the hoe.
func TestBuildInSurvivalFetchesSeedEatenBeforeTheGrassIsCleared(t *testing.T) {
	for _, spare := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		beds := []protocol.BlockPos{{5, 1, 5}, {7, 1, 5}, {9, 1, 5}}
		carrot := itemID(t, "carrot")
		var cells []BuildCell
		for _, bed := range beds {
			cells = append(cells, BuildCell{Pos: bed, Block: "farmland"}, BuildCell{Pos: above(bed), Block: "carrots"})
		}
		s.lay(cells, slotStack{idDirt, 1, 601}, slotStack{idHoe, 1, 602}, slotStack{carrot, 3, 603})
		if spare {
			s.r.chestFor(s.chest)[26] = slotStack{carrot, 8, 700}
		}
		for _, bed := range beds[1:] {
			s.w[bed], s.w[above(bed)] = "grass_block", "short_grass"
		}
		s.after = func(at protocol.BlockPos) {
			if s.w[at] != "carrots" {
				return
			}
			tick := s.r.onTick
			s.r.onTick = func() {
				tick()
				s.takeAll(carrot)
				s.r.onTick = tick
			}
		}
		rep := s.run(t)
		if spare {
			if wrong := s.wrong(s.cells); len(wrong) > 0 || rep.Placed != rep.Total {
				t.Errorf("more in the chest: wrong %v, report %+v", wrong, rep)
			}
		} else if s.w[above(beds[1])] != "short_grass" || rep.Cleared != 0 || rep.Lacking["carrot"] == 0 || s.r.opens != 2 {
			// The first load, and one trip that found no more.
			t.Errorf("none in the chest: %s, %d chest visits, report %+v", s.w[above(beds[1])], s.r.opens, rep)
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

// A build that was cancelled, or dropped without a stop, leaves what it emptied
// on the unit. The next one takes it back, and never a bucket the unit came
// with.
func TestBuildInSurvivalGivesBackWhatAStoppedBuildEmptied(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  int
		stop bool
	}{{"cancelled", 0, true}, {"dropped", 0, false}, {"cancelled with its own", 1, true}, {"dropped with its own", 1, false}} {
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

// emptied is the slot of the bucket a build emptied, apart from any the test
// put in the last one.
func (s *tillSite) emptied(t *testing.T) int {
	t.Helper()
	for slot, held := range s.r.inv[:35] {
		if held.item == idBucket && held.count > 0 {
			return slot
		}
	}
	t.Fatal("no emptied bucket is carried")
	return 0
}

func (s *tillSite) put(slot int, held slotStack) {
	s.r.inv[slot] = held
	s.r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: instance(held)})
}

func TestBuildInSurvivalKeepsABucketItCannotCallItsLastBuilds(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  int
		// between changes what the unit carries before the next build.
		between func(*testing.T, *tillSite)
		kept    int
	}{
		// What the unit holds now is not what the build left on it.
		{"the emptied one swapped for another in its slot", 0, func(t *testing.T, s *tillSite) {
			slot := s.emptied(t)
			s.r.give(slot, 0, 0)
			s.r.give(slot, idBucket, 1)
		}, 1},
		{"the emptied one gone and its own kept", 1, func(t *testing.T, s *tillSite) {
			s.r.give(s.emptied(t), 0, 0)
		}, 1},
		// What went may have been the emptied one.
		{"its own gone", 1, func(_ *testing.T, s *tillSite) { s.r.give(35, 0, 0) }, 1},
		{"topped up", 0, func(t *testing.T, s *tillSite) {
			held := s.r.inv[s.emptied(t)]
			held.count++
			s.put(s.emptied(t), held)
		}, 2},
		{"moved", 0, func(t *testing.T, s *tillSite) {
			slot := s.emptied(t)
			held := s.r.inv[slot]
			s.put(slot, slotStack{})
			s.put(35, held)
		}, 1},
		// One gained beside the emptied one leaves that one still known.
		{"given another", 0, func(_ *testing.T, s *tillSite) { s.r.give(35, idBucket, 1) }, 1},
	} {
		s := newTillSite(t, "wheat_field", 0)
		if tc.own > 0 {
			s.r.give(35, idBucket, tc.own)
		}
		j := record(t)
		b := s.start(j)
		s.stepUntil(t, b, func() bool { return !s.chestOpen() && s.count("water") == 1 })
		b.Stop(s.r)
		tc.between(t, s)
		s.finishBuild(t, s.start(j))
		if held := s.r.have("bucket"); held != tc.kept {
			t.Errorf("%s: the unit holds %d empty buckets, want %d", tc.name, held, tc.kept)
		}
	}
}

// Nothing outlives the process to say the bucket was not the unit's.
func TestBuildInSurvivalKeepsWhatItCarriesAfterARestart(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	b := s.start(record(t))
	s.stepUntil(t, b, func() bool { return !s.chestOpen() && s.count("water") == 1 })
	b.Stop(s.r)
	s.finishBuild(t, s.start(record(t)))
	if held := s.r.have("bucket"); held != 1 {
		t.Fatalf("the unit holds %d empty buckets, want 1", held)
	}
}

// A build cancelled before it looked at anything, or one with no chest to take
// from, has emptied none of what the unit carries.
func TestBuildInSurvivalOwesNothingForABuildThatEmptiedNothing(t *testing.T) {
	for _, chestless := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		j := record(t)
		if chestless {
			b := NewBuild(s.cw, s.r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{9, 1, 9}, Block: "dirt"}}}, WithScaffold(j))
			b.Step(context.Background(), s.r)
			s.r.give(35, idBucket, 1)
			b.Stop(s.r)
		} else {
			s.r.give(35, idBucket, 1)
			s.start(j).Stop(s.r)
		}
		s.finishBuild(t, s.start(j))
		if held := s.r.have("bucket"); held != 1 {
			t.Errorf("chestless %v: the unit holds %d empty buckets, want 1", chestless, held)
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

// A build makes one trip for a second hoe, and not one for each bed left.
func TestBuildInSurvivalGoesOnlyOnceForASecondHoe(t *testing.T) {
	s := wornOut(t)
	s.r.chestFor(s.chest)[26] = slotStack{}
	b := s.start(record(t))
	rep := s.finishBuild(t, b)
	if s.count("farmland") != 3 || b.hoeTrips != 1 {
		t.Fatalf("%d beds, %d trips, %+v", s.count("farmland"), b.hoeTrips, rep)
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

// The server can answer between any two looks at the inventory, so the count
// and the stacks have to come from one.
func TestBuildInSurvivalReadsBucketsFromOneLook(t *testing.T) {
	own := belief.Item{Slot: 35, Name: "bucket", Count: 1, StackNetworkID: 1}
	emptied := belief.Item{Slot: 4, Name: "bucket", Count: 1, StackNetworkID: 2}
	held := belief.Snapshot{Inventory: []belief.Item{own, emptied}}
	deposited := belief.Snapshot{Inventory: []belief.Item{own}}
	for _, noting := range []bool{true, false} {
		for answered := range 6 {
			looks, after := 0, 6
			self := func() belief.Snapshot {
				if looks++; looks > after {
					return deposited
				}
				return held
			}
			b := NewBuild(nil, self, BuildSpec{Materials: &tillChest}, WithScaffold(record(t)))
			b.stage, b.ownEmpties = bsPick, 1
			if noting {
				looks, after = 0, answered
			}
			b.noteBuckets()
			if noting {
				looks, after = 0, 0
			} else {
				looks, after = 0, answered
			}
			if got := b.countOwn(); got != 1 {
				t.Errorf("answered after look %d while noting %v: %d of its own, want 1", answered, noting, got)
			}
		}
	}
}

// A trip cut short once the chest has given the hoe is a trip made.
func TestBuildInSurvivalTakesNoThirdHoeAfterACutTrip(t *testing.T) {
	s := wornOut(t)
	s.r.chestFor(s.chest)[25] = slotStack{idHoe, 1, 701}
	b := s.start(record(t))
	s.stepUntil(t, b, func() bool { return b.seekHoe && s.r.have("wooden_hoe") == 2 })
	b.Stop(s.r)
	b.Resume()
	rep := s.finishBuild(t, b)
	if s.stock(idHoe) != 1 || s.count("farmland") != 42 {
		t.Fatalf("%d hoes left in the chest, %d beds, %+v", s.stock(idHoe), s.count("farmland"), rep)
	}
}

// An interrupted build is stopped again when it is cancelled, by which time the
// chest's bucket may have gone and one of the unit's own arrived.
func TestBuildInSurvivalNotesNothingWhenStoppedAgain(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	j := record(t)
	b := s.start(j)
	s.stepUntil(t, b, func() bool { return !s.chestOpen() && s.count("water") == 1 })
	b.Stop(s.r)
	slot := s.emptied(t)
	s.r.give(slot, 0, 0)
	s.r.give(slot, idBucket, 1)
	b.Stop(s.r)
	s.finishBuild(t, s.start(j))
	if held := s.r.have("bucket"); held != 1 {
		t.Fatalf("the unit holds %d empty buckets, want 1", held)
	}
}

// The answer to a pour can arrive after the last step, and then the stop is the
// only look at it.
func TestBuildInSurvivalNotesWhatArrivedBeforeTheStop(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		s := newTillSite(t, "wheat_field", 0)
		j := record(t)
		b := s.start(j)
		if resumed {
			s.stepUntil(t, b, s.chestOpen)
			b.Stop(s.r)
			b.Resume()
		}
		s.stepUntil(t, b, func() bool { return !s.chestOpen() && s.r.have("water_bucket") == 1 })
		for slot, held := range s.r.inv {
			if held.item == extraBlocks["water_bucket"] && held.count > 0 {
				s.r.give(slot, idBucket, 1)
			}
		}
		b.Stop(s.r)
		s.finishBuild(t, s.start(j))
		if held := s.r.have("bucket"); held != 0 {
			t.Errorf("resumed %v: the unit holds %d empty buckets, want 0", resumed, held)
		}
	}
}

// A crop left out of the plan is in no load, so no trip is made for its seed.
func TestBuildInSurvivalGoesForNoSeedItWillNotPlant(t *testing.T) {
	s := newTillSite(t, "wheat_field", 0)
	bed := protocol.BlockPos{5, 1, 5}
	s.lay([]BuildCell{{Pos: bed, Block: "farmland"}, {Pos: above(bed), Block: "carrots"}},
		slotStack{idDirt, 1, 601}, slotStack{idHoe, 1, 602}, slotStack{itemID(t, "carrot"), 1, 603})
	// Found standing when the stamp was planned, over soil that is no bed.
	s.w[bed], s.w[above(bed)] = "grass_block", "carrots"
	rep := s.run(t)
	if s.r.opens != 1 || rep.Cleared != 0 {
		t.Fatalf("%d chest visits, %+v", s.r.opens, rep)
	}
}
