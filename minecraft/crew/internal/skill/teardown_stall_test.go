package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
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
	for name, onGround := range map[string]bool{"off the ground": false, "on the ground": true} {
		t.Run(name, func(t *testing.T) {
			w := flatWorld(90)
			far := protocol.BlockPos{80, 1, 80}
			w[far] = "netherrack"
			r := newRig(t, w, feetAt(2, 1, 2))
			j := record(t, far)
			log := &capture{}
			td := NewRemoveScaffold(w, r.self, j, false, WithLogger(log))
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
				t.Errorf("log = %+v", log.lines)
			}
		})
	}
}

// A fight moves the unit and pauses the work, so the wait starts over.
func TestAResumedRemovalHasItsFullWaitAgain(t *testing.T) {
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
