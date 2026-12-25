package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

// hung is a unit the world holds where it is, taking every input and going
// nowhere.
type hung struct {
	*rig
	at       act.Pose
	onGround bool
}

func (h hung) Pose() act.Pose {
	p := h.at
	p.OnGround = h.onGround
	return p
}

func TestARemovalThatStallsFailsAndSaysSo(t *testing.T) {
	t.Parallel()
	for name, onGround := range map[string]bool{"off the ground": false, "on the ground": true} {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(90)
			far := protocol.BlockPos{80, 1, 80}
			w[far] = "netherrack"
			r := newRig(t, w, feetAt(2, 1, 2))
			j := record(t, far)
			log := &capture{}
			self := func() belief.Snapshot {
				s := r.self()
				s.Vehicle = 7
				return s
			}
			td := NewRemoveScaffold(w, self, j, false, WithLogger(log))
			a := hung{rig: r, at: r.Pose(), onGround: onGround}

			var st Status
			var err error
			ticks := 0
			for st = Running; st == Running && ticks < 4*stallTicks; ticks++ {
				before := r.ticks
				st, err = td.Step(context.Background(), a)
				if st == Running && r.ticks != before+1 {
					t.Fatalf("tick %d sent %d inputs", ticks, r.ticks-before)
				}
			}

			if st != Failed || !errors.Is(err, errCleanupStalled) {
				t.Fatalf("status %v, err %v after %d ticks", st, err, ticks)
			}
			if len(j.All(0)) != 1 {
				t.Errorf("%d blocks recorded, want the one left standing", len(j.All(0)))
			}
			if len(log.lines) == 0 || log.lines[len(log.lines)-1].event != "scaffold_stalled" {
				t.Fatalf("log = %+v", log.lines)
			}
			fields := log.lines[len(log.lines)-1].fields
			if fields["riding"] != int64(7) || fields["on_ground"] != onGround || fields["feet_y"] != a.at.Feet.Y() {
				t.Errorf("fields = %+v", fields)
			}
		})
	}
}

// A fight moves the unit and pauses the work, so the wait starts over.
func TestAResumedRemovalHasItsFullWaitAgain(t *testing.T) {
	t.Parallel()
	w := flatWorld(90)
	far := protocol.BlockPos{80, 1, 80}
	w[far] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 2))
	td := NewTeardown(w, r.self, record(t, far))
	a := hung{rig: r, at: r.Pose()}
	for i := 0; i < 3*stallTicks; i++ {
		if i%(stallTicks/2) == 0 {
			td.Resume()
		}
		if st, err := td.Step(context.Background(), a); st != Running {
			t.Fatalf("tick %d: status %v, err %v", i, st, err)
		}
	}
}

// hopping is a unit that leaves the ground and comes back to the same spot.
type hopping struct {
	*rig
	at act.Pose
}

func (h hopping) Pose() act.Pose {
	p := h.at
	if h.ticks%20 < 10 {
		p.Feet[1] += 1.25
		p.OnGround = false
	}
	return p
}

func TestAUnitHoppingInPlaceStillStalls(t *testing.T) {
	t.Parallel()
	w := flatWorld(90)
	far := protocol.BlockPos{80, 1, 80}
	w[far] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 2))
	td := NewTeardown(w, r.self, record(t, far))
	a := hopping{rig: r, at: r.Pose()}

	var st Status
	var err error
	for i := 0; st == Running && i < 4*stallTicks; i++ {
		st, err = td.Step(context.Background(), a)
	}

	if st != Failed || !errors.Is(err, errCleanupStalled) {
		t.Fatalf("status %v, err %v", st, err)
	}
}

// aloft is a unit left hanging off the ground once nothing is recorded.
type aloft struct {
	*rig
	journal *scaffold.Journal
	at      *act.Pose
}

func (h aloft) Pose() act.Pose {
	if len(h.journal.All(0)) > 0 {
		return h.rig.Pose()
	}
	if *h.at == (act.Pose{}) {
		*h.at = h.rig.Pose()
		h.at.OnGround = false
	}
	return *h.at
}

func TestAStallOnTheWayBackWithEverythingDownIsDone(t *testing.T) {
	w := flatWorld(20)
	pillar := protocol.BlockPos{9, 1, 6}
	w[pillar] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 6))
	j := record(t)
	if err := j.AddAway(0, [3]int32(pillar), "netherrack"); err != nil {
		t.Fatal(err)
	}
	td := NewTeardown(w, r.self, j)
	a := aloft{rig: r, journal: j, at: &act.Pose{}}

	var st Status
	var err error
	ticks := 0
	for ; st == Running && ticks < 4*stallTicks; ticks++ {
		st, err = td.Step(context.Background(), a)
	}

	if st != Done || err != nil || len(j.All(0)) != 0 {
		t.Fatalf("status %v, err %v, %d recorded", st, err, len(j.All(0)))
	}
	if ticks < stallTicks {
		t.Errorf("done after %d ticks, so the walk back never stuck", ticks)
	}
}

// lofted is a unit that can be reported off the ground, and counts the pushes
// sent while it is.
type lofted struct {
	*rig
	up     bool
	pushes int
}

func (l *lofted) Pose() act.Pose {
	p := l.rig.Pose()
	if l.up {
		p.OnGround = false
	}
	return p
}

func (l *lofted) Tick(in act.Input) error {
	if l.up && (in.Forward != 0 || in.Jump) {
		l.pushes++
	}
	return l.rig.Tick(in)
}

func TestAUnitLandsAfterABreakItWalkedToAndPushesOnTheWayBack(t *testing.T) {
	w := flatWorld(20)
	pillar := protocol.BlockPos{9, 1, 6}
	w[pillar] = "netherrack"
	r := newRig(t, w, feetAt(2, 1, 6))
	j := record(t)
	if err := j.AddAway(0, [3]int32(pillar), "netherrack"); err != nil {
		t.Fatal(err)
	}
	td := NewTeardown(w, r.self, j)
	a := &lofted{rig: r}
	step := func() {
		t.Helper()
		if st, err := td.Step(context.Background(), a); st != Running {
			t.Fatalf("status %v, err %v", st, err)
		}
	}

	for i := 0; len(j.All(0)) > 0 && i < 400; i++ {
		step()
	}
	a.up = true
	for i := 0; i < 20; i++ {
		step()
	}
	if a.pushes != 0 {
		t.Errorf("%d pushes before landing from the break", a.pushes)
	}

	a.up = false
	for i := 0; i < 5; i++ {
		step()
	}
	a.up, a.pushes = true, 0
	for i := 0; i < 5; i++ {
		step()
	}
	if a.pushes == 0 {
		t.Error("no push while off the ground on the way back")
	}
}
