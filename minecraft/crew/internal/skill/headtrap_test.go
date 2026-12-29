package skill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// headShaft is pitShaft with the unit's head inside the named block.
func headShaft(t *testing.T, name string) (simWorld, *rig, Skill) {
	t.Helper()
	w, r, s := pitShaft(t, emptyJournal(t))
	w[protocol.BlockPos{20, -1, 20}] = name
	return w, r, s
}

func TestShaftBreaksTheBlockAtItsHeadAndClimbsOut(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cobblestone", "stone", "gravel", "oak_leaves"} {
		w, r, s := headShaft(t, name)

		if st, err := r.run(s, 8000); st != Done || err != nil {
			t.Fatalf("%s: status %v, err %v", name, st, err)
		}
		if len(r.cleared) == 0 || r.cleared[0] != (protocol.BlockPos{20, -1, 20}) {
			t.Errorf("%s: cleared %v first, want the block at the head", name, r.cleared)
		}
		if n := w[protocol.BlockPos{20, -1, 20}]; n == name && name != "cobblestone" {
			t.Errorf("%s still stands at the head", name)
		}
	}
}

func TestShaftBreaksBothBlocksOfATwoBlockLid(t *testing.T) {
	t.Parallel()
	w, r, s := headShaft(t, "cobblestone")
	w[protocol.BlockPos{20, 0, 20}] = "cobblestone"

	if st, err := r.run(s, 8000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	want := []protocol.BlockPos{{20, -1, 20}, {20, 0, 20}}
	if len(r.cleared) < 2 || r.cleared[0] != want[0] || r.cleared[1] != want[1] {
		t.Errorf("cleared %v first, want %v", r.cleared, want)
	}
}

func TestShaftLeavesABlockAtItsHeadThatItMayNotBreak(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(simWorld){
		"a chest":        func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "chest" },
		"planks":         func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "oak_planks" },
		"bedrock":        func(w simWorld) { w[protocol.BlockPos{20, -1, 20}] = "bedrock" },
		"water beside":   func(w simWorld) { w[protocol.BlockPos{21, -1, 20}] = "water" },
		"lava beside":    func(w simWorld) { w[protocol.BlockPos{20, -1, 21}] = "lava" },
		"gravel on top":  func(w simWorld) { w[protocol.BlockPos{20, 0, 20}] = "gravel" },
		"unknown beside": func(w simWorld) { delete(w, protocol.BlockPos{19, -1, 20}) },
	} {
		w, r, s := headShaft(t, "stone")
		change(w)
		before := w[protocol.BlockPos{20, -1, 20}]

		st, err := r.run(s, 8000)

		if st != Failed || err == nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
		if r.breaks != 0 || w[protocol.BlockPos{20, -1, 20}] != before {
			t.Errorf("%s: %d blocks broken", name, r.breaks)
		}
	}
}

// Each task is a new skill; only the memory lasts.
func TestTrappedUnitHoldsOffBetweenFailedClimbs(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	traps := NewTrapMemory()
	traps.now = func() time.Time { return now }
	log := &capture{}
	w, r, _ := headShaft(t, "bedrock")
	task := func() Skill {
		s, err := NewMineShaft(w, r.self, shaftSpec(2, 0, 0), WithScaffold(emptyJournal(t)), WithTrapMemory(traps), WithLogger(log))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	steps := func(s Skill, n int) Status {
		st := Running
		for i := 0; i < n && st == Running; i++ {
			st, _ = s.Step(context.Background(), r)
		}
		return st
	}

	if st := steps(task(), 8000); st != Failed {
		t.Fatalf("first task: status %v", st)
	}
	wait := trapWait
	for range 6 {
		s := task()
		if st := steps(s, 500); st != Running {
			t.Fatalf("status %v before %v was up", st, wait)
		}
		if why, ok := s.(*MineShaft).Waiting(); !ok || !strings.Contains(why, "bedrock") {
			t.Fatalf("waiting %q, %v", why, ok)
		}
		now = now.Add(wait)
		if st := steps(s, 500); st != Failed {
			t.Fatalf("status %v once %v was up", st, wait)
		}
		wait = min(2*wait, trapWaitMax)
	}
	said := 0
	for _, l := range log.lines {
		if l.event == "trap_backoff" {
			said++
		}
	}
	if said != 1 {
		t.Errorf("said why %d times, want once", said)
	}

	// A different block at the head is tried at once.
	s := task()
	if st := steps(s, 100); st != Running {
		t.Fatalf("status %v, want a hold", st)
	}
	w[protocol.BlockPos{20, -1, 20}] = "cobblestone"
	if st := steps(s, 8000); st != Done {
		t.Errorf("status %v with a breakable block at the head and the wait not up", st)
	}
}

// Open ground with a block at the head is no pit, yet no walk leaves it.
func TestGoHomeBreaksTheBlockAtItsHead(t *testing.T) {
	t.Parallel()
	w := flatWorld(40)
	w[protocol.BlockPos{4, 2, 4}] = "cobblestone"
	r := withPickaxe(newRig(t, w, feetAt(4, 1, 4)))

	st, err := goHomeFrom(w, r, emptyJournal(t))

	if st != Done || err != nil || w[protocol.BlockPos{4, 2, 4}] != "air" {
		t.Fatalf("status %v, err %v, head %q", st, err, w[protocol.BlockPos{4, 2, 4}])
	}
}
