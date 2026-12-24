package skill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// lateWorld is a simWorld whose blocks have not arrived until the rig has
// ticked `after` times; a negative after means they never do.
type lateWorld struct {
	simWorld
	r     *rig
	after int
}

func (w *lateWorld) arrived() bool { return w.after >= 0 && w.r.ticks >= w.after }

func (w *lateWorld) Loaded(protocol.BlockPos) bool { return w.arrived() }

func (w *lateWorld) Block(p protocol.BlockPos) (string, bool) {
	if !w.arrived() {
		return "", false
	}
	return w.simWorld.Block(p)
}

func (w *lateWorld) BlockHash(p protocol.BlockPos) (uint32, bool) {
	if !w.arrived() {
		return 0, false
	}
	return w.simWorld.BlockHash(p)
}

func TestMineWaitsForChunksThatArriveLate(t *testing.T) {
	sim := quarry()
	r := withPickaxe(newRig(t, sim, feetAt(2, 1, 2)))
	w := &lateWorld{simWorld: sim, r: r, after: 200}
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0)
	st, err := r.run(m, 1500)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
	}
}

func TestMineFailsWhenChunksNeverArrive(t *testing.T) {
	sim := quarry()
	r := withPickaxe(newRig(t, sim, feetAt(2, 1, 2)))
	w := &lateWorld{simWorld: sim, r: r, after: -1}
	m := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0)
	st, err := r.run(m, chunkWaitTicks+100)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "chunk is not loaded") {
		t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
	}
	if r.ticks < chunkWaitTicks || r.ticks > chunkWaitTicks+2 {
		t.Errorf("gave up after %d ticks, want the %d-tick bound", r.ticks, chunkWaitTicks)
	}
}

func TestMineDoesNotWaitWhenEverythingIsLoaded(t *testing.T) {
	sim := simWorld{}
	sim.platform(0, 8, 0, 8)
	r := withPickaxe(newRig(t, sim, feetAt(2, 1, 2)))
	w := &lateWorld{simWorld: sim, r: r, after: 0}
	st, err := NewMineBlock(w, r.self, "stone", "cobblestone", "pickaxe", 2, 0).Step(context.Background(), r)
	if st != Failed || err == nil || err.Error() != "no reachable stone within 24 blocks" {
		t.Fatalf("status %v, err %v", st, err)
	}
}

func TestChestSkillsWaitForTheChestsChunk(t *testing.T) {
	for name, build := range map[string]func(ChestWorld, *rig) Skill{
		"withdraw": func(w ChestWorld, r *rig) Skill {
			return NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16})
		},
		"deposit": func(w ChestWorld, r *rig) Skill {
			return NewDepositChest(w, r.self, storage, "cobblestone", 16)
		},
	} {
		t.Run(name, func(t *testing.T) {
			sim := haulWorld()
			r := haulRig(t, sim)
			r.give(1, idCobblestone, 16)
			r.fillAt(1, srcA, 0, slotStack{idCobblestone, 16, 700})
			// Longer than the three 5-second attempts that used to fail a haul.
			w := &lateWorld{simWorld: sim, r: r, after: 400}
			st, err := r.run(build(w, r), 1000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
			}
		})
	}
}

func TestExploreWaitsForChunksThatArriveLate(t *testing.T) {
	for name, box := range map[string]Area{
		"box around the unit": {Min: protocol.BlockPos{0, 0, 0}, Max: protocol.BlockPos{20, 3, 20}},
		"box to travel to":    {Min: protocol.BlockPos{30, 0, 0}, Max: protocol.BlockPos{40, 3, 10}},
	} {
		t.Run(name, func(t *testing.T) {
			sim := flatWorld(45)
			sim[protocol.BlockPos{box.Max.X() - 2, 1, 2}] = "stone"
			r := newRig(t, sim, feetAt(2, 1, 2))
			w := &lateWorld{simWorld: sim, r: r, after: 200}
			st, err := r.run(NewExplore(w, r.self, "stone", box, nil), 2000)
			if st != Done || err != nil {
				t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
			}
		})
	}
}

// chestOnly is a lateWorld whose chest blocks arrive ahead of the ground.
type chestOnly struct{ *lateWorld }

func (w chestOnly) Block(p protocol.BlockPos) (string, bool) {
	if w.simWorld[p] == "chest" {
		return "chest", true
	}
	return w.lateWorld.Block(p)
}

func (w chestOnly) Loaded(p protocol.BlockPos) bool { return w.arrived() }

func TestWithdrawWaitsForTheGroundAroundTheChest(t *testing.T) {
	sim := haulWorld()
	r := haulRig(t, sim)
	r.fillAt(1, srcA, 0, slotStack{idCobblestone, 16, 700})
	w := chestOnly{&lateWorld{simWorld: sim, r: r, after: 400}}
	st, err := r.run(NewWithdrawChest(w, r.self, srcA, map[string]int{"cobblestone": 16}), 1000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
	}
}

// columnWorld has only the sections from a height up.
type columnWorld struct {
	simWorld
	from int32
}

func (w columnWorld) Loaded(p protocol.BlockPos) bool { return p.Y() >= w.from }

func TestAColumnWithOnlyTheAirAboveItIsNotLoaded(t *testing.T) {
	if !unloadedAround(columnWorld{from: 64}, protocol.BlockPos{2, 64, 2}, defaultRadius, nil) {
		t.Error("ground that never arrived under a unit's feet counted as loaded")
	}
}

func TestAnUnhurriedWaitIsNotForAVisitThatComesBack(t *testing.T) {
	sim := haulWorld()
	r := haulRig(t, sim)
	w := &lateWorld{simWorld: sim, r: r, after: -1}
	st, err := r.run(NewWithdrawChest(w, r.self, srcA, nil, Hurried()), chunkWaitTicks)
	if st != Failed || !errors.Is(err, ErrChestChunkNotLoaded) || r.ticks > waitTicks {
		t.Fatalf("status %v, err %v after %d ticks", st, err, r.ticks)
	}
}
