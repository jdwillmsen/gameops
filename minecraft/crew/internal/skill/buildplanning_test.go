package skill

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// stillest runs a build and reports the most ticks it went between blocks.
type stillest struct {
	*Build
	tick, changed, seen, longest int
}

func (s *stillest) Step(ctx context.Context, a Actuator) (Status, error) {
	st, err := s.Build.Step(ctx, a)
	s.tick++
	if n := s.built(); n != s.seen {
		s.seen, s.changed = n, s.tick
	}
	s.longest = max(s.longest, s.tick-s.changed)
	return st, err
}

// halfBuiltLighthouse is a lighthouse stamp with its first 163 blocks already
// up, on open ground, which a survival unit is asked to finish.
func halfBuiltLighthouse(t *testing.T) (*rig, simWorld, *Build) {
	t.Helper()
	bp, err := blueprint.LoadFS(blueprints.Files, "lighthouse.json")
	if err != nil {
		t.Fatal(err)
	}
	w := simWorld{}
	w.fill("air", -40, 1, -40, 67, 29, 67)
	w.fill("dirt", -40, 0, -40, 67, 0, 67)
	w[chestPos] = "chest"
	cw := clickWorld{w, map[protocol.BlockPos]map[string]any{}}
	r := newRig(t, w, feetAt(1, 1, 1))
	r.Actuator = act.New(r, 1, act.Pose{Feet: feetAt(1, 1, 1), OnGround: true}, path.NewSolid(cw))
	r.Actuator.ItemNames(itemTable)
	cells := BlueprintCells(bp, protocol.BlockPos{9, 1, 9}, 0)
	stockChest(r, cells)
	readBack(r, cw, w, cells, func(BuildCell) {})
	for _, c := range cells[:163] {
		w[c.Pos], cw.states[c.Pos] = c.Block, c.States
	}
	chest := chestPos
	return r, w, NewBuild(cw, r.self, BuildSpec{Name: "lighthouse", Cells: cells, Materials: &chest}, WithScaffold(record(t)))
}

// A lighthouse started again part way up has a gallery's worth of cells out of
// reach, all served from the same few spots that cannot be walked to. On open
// ground each such walk searches as far as it may before it fails.
func TestBuildDoesNotStandSearchingForTheSameDeadWalks(t *testing.T) {
	t.Parallel()
	r, w, b := halfBuiltLighthouse(t)
	log := &capture{}
	b.log = log
	// A clock on which each look at it is a second of work.
	var clock time.Time
	b.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	s := &stillest{Build: b}
	if st, err := r.run(s, 40000); st != Done || err != nil {
		t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
	}
	if rep := b.Report(); rep.Placed+rep.AlreadyCorrect != rep.Total || rep.ScaffoldLeft != 0 || w.count("netherrack") != 0 {
		t.Errorf("report %+v, %d netherrack left", rep, w.count("netherrack"))
	}
	// Without the memory of dead walks this is some three thousand.
	if s.longest > 1000 {
		t.Errorf("stood for %d ticks without building", s.longest)
	}
	slow := 0
	for _, l := range log.lines {
		if l.event != "blueprint_planning_slow" {
			continue
		}
		slow++
		if l.fields["blueprint"] != "lighthouse" || l.fields["progress"].(int) < 163 || l.fields["seconds"].(int) < 5 {
			t.Errorf("logged %v", l.fields)
		}
	}
	if slow == 0 {
		t.Error("slow planning was not logged")
	}
}

func TestADeadWalkIsForgottenWhenTheUnitMoves(t *testing.T) {
	from, to := protocol.BlockPos{1, 1, 1}, protocol.BlockPos{5, 6, 5}
	var d deadWalks
	d.remember(from, to, path.ErrNoPath)
	if err := d.lookup(from, to); !errors.Is(err, path.ErrNoPath) {
		t.Errorf("lookup gave %v", err)
	}
	if err := d.lookup(protocol.BlockPos{2, 1, 1}, to); err != nil {
		t.Errorf("from another cell: %v", err)
	}
}

// Everything that changes what can be walked on empties the memory: a block
// counted, soil laid for a bed, a pillar chosen or taken down, and whatever
// happened while the unit was away.
func TestADeadWalkIsForgottenWhenTheWorldChanges(t *testing.T) {
	at := protocol.BlockPos{5, 1, 5}
	for name, change := range map[string]func(*rig, *Build){
		"a block placed":  func(_ *rig, b *Build) { b.rep.Placed++; b.noteBuilt() },
		"a block cleared": func(_ *rig, b *Build) { b.rep.Cleared++; b.noteBuilt() },
		"a resume":        func(_ *rig, b *Build) { b.Resume() },
		"soil laid": func(_ *rig, b *Build) {
			chest := chestPos
			b.spec = BuildSpec{Cells: []BuildCell{{Pos: at, Block: "farmland"}}, Materials: &chest}
			b.verify(b.spec.Cells[0])
		},
		"a pillar chosen": func(r *rig, b *Build) {
			b.search = newPillarSearch([]pillarChoice{{base: protocol.BlockPos{3, 1, 1}, height: 1, cells: []int{0}}}, nil)
			b.search.pending = []int{0}
			for b.search != nil {
				b.searchPillar(r)
			}
		},
		"a pillar taken down": func(r *rig, b *Build) { b.takeDown(r) },
	} {
		w := flatWorld(14)
		w[at] = "dirt"
		r := creativeRig(t, w, 1, 1, 1)
		b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{5, 3, 5}, Block: "oak_planks"}}}, WithScaffold(record(t)))
		from, to := protocol.BlockPos{1, 1, 1}, protocol.BlockPos{5, 6, 5}
		b.dead.remember(from, to, path.ErrNoPath)
		change(r, b)
		if err := b.dead.lookup(from, to); err != nil {
			t.Errorf("%s: still remembered", name)
		}
	}
}
