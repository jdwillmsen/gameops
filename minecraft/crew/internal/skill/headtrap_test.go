package skill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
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

var headChest = protocol.BlockPos{10, 1, 4}

// headWalk is open ground with a chest a few steps off and the unit's head in
// the named block.
func headWalk(t *testing.T, name string) (simWorld, *rig) {
	t.Helper()
	w := flatWorld(20)
	w[headChest] = "chest"
	w[protocol.BlockPos{4, 2, 4}] = name
	return w, withPickaxe(newRig(t, w, feetAt(4, 1, 4)))
}

func TestStoppingAWithdrawMidDigEndsTheBreak(t *testing.T) {
	t.Parallel()
	w, r := headWalk(t, "stone")
	s := NewWithdrawChest(w, r.self, headChest, map[string]int{"cobblestone": 1}, WithScaffold(emptyJournal(t)))
	for i := 0; r.breaking == nil; i++ {
		if st, err := s.Step(context.Background(), r); st != Running || i > 2000 {
			t.Fatalf("status %v, err %v, no break started", st, err)
		}
	}

	s.(Stopper).Stop(r)

	if r.aborts != 1 {
		t.Errorf("%d aborts, want 1", r.aborts)
	}
}

func TestTrappedWithdrawHoldsOffAndSaysSo(t *testing.T) {
	t.Parallel()
	w, r := headWalk(t, "bedrock")
	traps := NewTrapMemory()
	task := func() Skill {
		return NewWithdrawChest(w, r.self, headChest, map[string]int{"cobblestone": 1}, WithScaffold(emptyJournal(t)), WithTrapMemory(traps))
	}
	if st, err := r.run(task(), 4000); st != Failed {
		t.Fatalf("first: status %v, err %v", st, err)
	}
	s := task()
	for i := 0; i < 2000; i++ {
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v, err %v, want a hold", st, err)
		}
	}
	if why, ok := s.(Waiter).Waiting(); !ok || !strings.Contains(why, "bedrock") {
		t.Errorf("waiting %q, %v", why, ok)
	}
}

type waitingSkill struct{ Skill }

func (waitingSkill) Waiting() (string, bool) { return "held", true }

func TestSkillsPassOnWhatTheirStepWaitsFor(t *testing.T) {
	t.Parallel()
	inner := waitingSkill{}
	lazy := &Lazy{steps: []Skill{inner}}
	for name, s := range map[string]Skill{
		"return_inventory": &ReturnInventory{step: inner},
		"return table":     &ReturnInventory{table: inner},
		"haul":             &Haul{sub: inner},
		"herd_store":       &HerdStore{steps: lazy},
		"farm_store":       &FarmStore{steps: lazy},
		"sequence":         &sequence{steps: []Skill{inner}},
		"upkeep chain":     &ToolUpkeep{chain: inner, inner: nil},
	} {
		w, ok := s.(Waiter)
		if !ok {
			t.Errorf("%s does not say what it waits for", name)
			continue
		}
		if why, ok := w.Waiting(); !ok || why != "held" {
			t.Errorf("%s: waiting %q, %v", name, why, ok)
		}
	}
}

func TestShaftLeavesABlockAtItsHeadThatWaterOrAnotherBlockNeeds(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]struct {
		at protocol.BlockPos
		to string
	}{
		"seagrass beside":  {protocol.BlockPos{21, -1, 20}, "seagrass"},
		"kelp beside":      {protocol.BlockPos{19, -1, 20}, "kelp"},
		"bubbles beside":   {protocol.BlockPos{20, -1, 19}, "bubble_column"},
		"coral beside":     {protocol.BlockPos{20, -1, 21}, "tube_coral_fan"},
		"a door on top":    {protocol.BlockPos{20, 0, 20}, "wooden_door"},
		"a torch on top":   {protocol.BlockPos{20, 0, 20}, "torch"},
		"a carpet on top":  {protocol.BlockPos{20, 0, 20}, "red_carpet"},
		"a chest on top":   {protocol.BlockPos{20, 0, 20}, "chest"},
		"planks on top":    {protocol.BlockPos{20, 0, 20}, "oak_planks"},
		"a sapling on top": {protocol.BlockPos{20, 0, 20}, "oak_sapling"},
	} {
		w, r, s := headShaft(t, "stone")
		w[change.at] = change.to

		st, err := r.run(s, 8000)

		if st != Failed || err == nil {
			t.Errorf("%s: status %v, err %v", name, st, err)
		}
		if r.breaks != 0 {
			t.Errorf("%s: %d blocks broken", name, r.breaks)
		}
	}
}

// A unit resting on its floor can read a hair under it.
func TestAChangedHeadBlockEndsTheHoldOfAUnitReadingJustUnderItsFloor(t *testing.T) {
	t.Parallel()
	w, r := headWalk(t, "bedrock")
	traps := NewTrapMemory()
	under := held{rig: r, at: mgl32.Vec3{4.5, 0.999998, 4.5}}
	climb := func() *climber {
		return &climber{world: w, self: r.self, goal: headChest, traps: traps}
	}
	c := climb()
	var err error
	for i := 0; err == nil && i < 100; i++ {
		_, err = c.step(under)
	}
	if err == nil {
		t.Fatal("the first climb did not fail")
	}
	c = climb()
	for range 20 {
		if _, err := c.step(under); err != nil {
			t.Fatalf("err %v, want a hold", err)
		}
	}
	w[protocol.BlockPos{4, 2, 4}] = "reinforced_deepslate"
	c = climb()
	for i := 0; i < 100; i++ {
		if _, err := c.step(under); err != nil {
			return
		}
	}
	t.Errorf("still holding with another block at the head: %q", c.waiting)
}

// The server may refuse the break itself, which the next task must not repeat
// at once.
func TestTrappedUnitHoldsOffAfterABreakTheServerRefuses(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	traps := NewTrapMemory()
	traps.now = func() time.Time { return now }
	w, r := headWalk(t, "stone")
	r.stallBreaks = true
	task := func() Skill {
		return NewGoHome(w, r.self, pitHome, 2, WithScaffold(emptyJournal(t)), WithTrapMemory(traps))
	}
	if st, err := r.run(task(), 4000); st != Failed {
		t.Fatalf("first: status %v, err %v", st, err)
	}
	s := task()
	for i := 0; i < 2000; i++ {
		if st, err := s.Step(context.Background(), r); st != Running {
			t.Fatalf("status %v after %d ticks, err %v, want a hold", st, i, err)
		}
	}
	now = now.Add(trapWait)
	if st, err := r.run(s, 4000); st != Failed {
		t.Errorf("after the wait: status %v, err %v", st, err)
	}
}

func TestABreakIsAbortedWhenItMayNoLongerBeMade(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]struct {
		at protocol.BlockPos
		to string
	}{
		"water beside":   {protocol.BlockPos{5, 2, 4}, "water"},
		"gravel above":   {protocol.BlockPos{4, 3, 4}, "gravel"},
		"unknown beside": {protocol.BlockPos{3, 2, 4}, ""},
	} {
		w, r := headWalk(t, "stone")
		s := NewGoHome(w, r.self, pitHome, 2, WithScaffold(emptyJournal(t)))
		for i := 0; r.breaking == nil; i++ {
			if st, err := s.Step(context.Background(), r); st != Running || i > 2000 {
				t.Fatalf("%s: status %v, err %v, no break started", name, st, err)
			}
		}
		if change.to == "" {
			delete(w, change.at)
		} else {
			w[change.at] = change.to
		}

		st, err := r.run(s, 4000)

		if st != Failed || r.aborts != 1 || r.breaks != 0 {
			t.Errorf("%s: status %v, err %v, %d aborts, %d broken", name, st, err, r.aborts, r.breaks)
		}
	}
}
