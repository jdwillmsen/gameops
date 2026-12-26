package life

import "testing"

func TestAUnitBeingDrainedTakesNothingFromItsKitChest(t *testing.T) {
	r, visits := kitRig(t)
	leaving := true
	r.l.Leaving(func() bool { return leaving })
	r.run(kitSettleTicks + 200)
	if len(*visits) != 0 {
		t.Fatalf("visits = %d, want none", len(*visits))
	}
	// Back in service, it rearms as before.
	leaving = false
	r.run(kitSettleTicks + 60)
	if len(*visits) != 1 {
		t.Errorf("visits = %d after undrain, want 1", len(*visits))
	}
}

func TestADrainDropsTheKitVisitUnderWay(t *testing.T) {
	r, visits := kitRig(t)
	leaving := false
	r.l.Leaving(func() bool { return leaving })
	for range kitSettleTicks + 40 {
		r.run(1)
		if len(*visits) == 1 {
			break
		}
	}
	if len(*visits) != 1 {
		t.Fatal("no visit started")
	}
	leaving = true
	r.run(20)
	if v := (*visits)[0]; v.stopped != 1 {
		t.Errorf("the visit was stopped %d times, want 1", v.stopped)
	}
	if r.l.KitBusy() {
		t.Error("the kit still reads busy")
	}
}

func TestAUnitBeingDrainedFetchesNoFood(t *testing.T) {
	r, visits := foodRig(t, 6)
	leaving := true
	r.l.Leaving(func() bool { return leaving })
	r.run(kitSettleTicks + 200)
	if len(*visits) != 0 {
		t.Fatalf("visits = %d, want none", len(*visits))
	}
	leaving = false
	r.run(kitSettleTicks + 30)
	if len(*visits) != 1 {
		t.Errorf("visits = %d after undrain, want 1", len(*visits))
	}
}

// A walk would pick up what lies about, after the unit has given up its own.
func TestAUnitBeingDrainedDoesNotWander(t *testing.T) {
	r := newRig(t, defaults, start)
	r.l.Leaving(func() bool { return true })
	r.run(3000)
	if d := dist(r.feet(), start); d > 0.01 {
		t.Errorf("moved %.2f blocks", d)
	}
}
