package life

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Lab run: a unit drained mid-fight kept fighting, took on a new hostile, and
// died with its items before the return began.
func TestADrainMidFightBreaksOffAndIgnoresANewHostile(t *testing.T) {
	r := newRig(t, defaults, start)
	r.give(0, 301, 1)
	z := mgl32.Vec3{21.5, 1, 20.5}
	r.spawn(50, "minecraft:zombie", z)
	for i := 0; i < 20; i++ {
		if !r.step() {
			t.Fatalf("tick %d: not fighting before the drain", i)
		}
	}
	if len(r.out.attacks()) == 0 {
		t.Fatal("never struck the zombie before the drain")
	}

	leaving := true
	r.l.Leaving(func() bool { return leaving })
	hitsBefore := len(r.out.attacks())
	d0 := dist(r.feet(), z)
	r.spawn(51, "minecraft:zombie", mgl32.Vec3{25.5, 1, 20.5})

	for i := 0; i < 80; i++ {
		r.step()
		z = z.Add(mgl32.Vec3{-0.02, 0, 0})
		r.moveTo(50, z)
	}

	if n := r.times("drain_broke_off"); n != 1 {
		t.Errorf("drain_broke_off logged %d times, want 1", n)
	}
	if d := dist(r.feet(), z); d <= d0 {
		t.Errorf("distance to the fight went from %.1f to %.1f, want the unit to break off", d0, d)
	}
	for _, h := range r.out.attacks()[hitsBefore:] {
		if h.TargetEntityRuntimeID == 51 {
			t.Fatal("engaged a new hostile after the drain")
		}
	}
}

func TestADrainingUnitStartsNoFightWithADistantHostile(t *testing.T) {
	r := newRig(t, defaults, start)
	r.give(0, 301, 1)
	r.l.Leaving(func() bool { return true })
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{25.5, 1, 20.5})
	for i := 0; i < 40; i++ {
		if r.step() {
			t.Fatalf("tick %d: started a fight while draining", i)
		}
	}
	if n := len(r.out.attacks()); n != 0 {
		t.Fatalf("%d attacks while draining, want none", n)
	}
}

func TestADrainingUnitDefendsWhenHit(t *testing.T) {
	r := newRig(t, defaults, start)
	r.give(0, 301, 1)
	r.l.Leaving(func() bool { return true })
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{22.5, 1, 20.5})
	r.hurt()
	if !r.step() {
		t.Fatal("a blow while draining was ignored")
	}
	r.run(30)
	if len(r.out.attacks()) == 0 {
		t.Fatal("did not defend after being hit while draining")
	}
}

func TestADrainingUnitDefendsWhenBlockedAtCloseRange(t *testing.T) {
	r := newRig(t, defaults, start)
	r.give(0, 301, 1)
	r.l.Leaving(func() bool { return true })
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{21.5, 1, 20.5})
	if !r.step() {
		t.Fatal("a hostile in melee reach while draining was ignored")
	}
	r.run(20)
	if len(r.out.attacks()) == 0 {
		t.Fatal("did not defend against a hostile blocking at close range")
	}
}

func TestADrainingUnitFallsBackToFightingWhenItCannotGetAway(t *testing.T) {
	r := newRig(t, defaults, start)
	for x := int32(0); x < 40; x++ {
		for z := int32(0); z < 40; z++ {
			if x != 20 || z != 20 {
				r.w.over[protocol.BlockPos{x, 0, z}] = "lava"
			}
		}
	}
	r.give(0, 301, 1)
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{22.5, 1, 20.5})
	r.run(10)
	r.l.Leaving(func() bool { return true })
	r.run(retreatLimit + 40)
	if n := r.times("drain_broke_off"); n != 1 {
		t.Errorf("drain_broke_off logged %d times, want 1", n)
	}
	if n := r.times("drain_fight_fallback"); n != 1 {
		t.Errorf("drain_fight_fallback logged %d times, want 1", n)
	}
	if len(r.out.attacks()) == 0 {
		t.Error("a draining unit that could not get away never fought")
	}
}

func TestAUnitThatIsNotDrainingStillFightsAsBefore(t *testing.T) {
	r := newRig(t, defaults, start)
	r.give(0, 301, 1)
	r.l.Leaving(func() bool { return false })
	r.spawn(50, "minecraft:zombie", mgl32.Vec3{21.5, 1, 20.5})
	for i := 0; i < 40; i++ {
		if !r.step() {
			t.Fatalf("tick %d: a unit in service left a fight", i)
		}
	}
	if len(r.out.attacks()) == 0 {
		t.Fatal("a unit in service never struck")
	}
	if n := r.times("drain_broke_off"); n != 0 {
		t.Errorf("drain_broke_off logged %d times for a unit in service", n)
	}
}

func TestADrainingUnitStillEats(t *testing.T) {
	r := eatingRig(t, 12, 20)
	r.l.Leaving(func() bool { return true })
	r.run(3)
	if r.uses() == 0 {
		t.Fatal("a draining unit did not eat")
	}
}

func TestADrainingUnitStillRests(t *testing.T) {
	r := restRig(t, testVitals, 9)
	r.l.Leaving(func() bool { return true })
	r.run(5)
	if !r.logged("rest") {
		t.Fatal("a draining unit did not rest")
	}
}

func TestADrainingWarriorBreaksOffASquadFight(t *testing.T) {
	r := newWarrior(t, "vanguard", start)
	r.give(0, 301, 1)
	z := mgl32.Vec3{21.5, 1, 20.5}
	spawnZombie(r, 50, z)
	r.run(20)
	if len(r.out.attacks()) == 0 {
		t.Fatal("the warrior never struck before the drain")
	}
	r.l.Leaving(func() bool { return true })
	d0 := dist(r.feet(), z)
	r.run(80)
	if n := r.times("drain_broke_off"); n != 1 {
		t.Errorf("drain_broke_off logged %d times, want 1", n)
	}
	if d := dist(r.feet(), z); d <= d0 {
		t.Errorf("warrior distance went from %.1f to %.1f, want a break-off", d0, d)
	}
}
