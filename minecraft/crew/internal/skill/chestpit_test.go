package skill

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

var yardChest = protocol.BlockPos{24, 1, 6}

// chestPit is pit with a chest up on the ground beyond it.
func chestPit(t *testing.T, depth, side int32) (simWorld, *rig, *scaffold.Journal) {
	t.Helper()
	w, r, j := pit(t, depth, side)
	w[yardChest] = "chest"
	return w, r, j
}

var chestVisits = map[string]func(simWorld, *rig, ...Option) Skill{
	"deposit": func(w simWorld, r *rig, o ...Option) Skill {
		return NewDepositChest(w, r.self, yardChest, "cobblestone", 4, o...)
	},
	"withdraw": func(w simWorld, r *rig, o ...Option) Skill {
		r.chest[0] = slotStack{idCobblestone, 8, 900}
		return NewWithdrawChest(w, r.self, yardChest, map[string]int{"cobblestone": 4}, o...)
	},
	"inspect": func(w simWorld, r *rig, o ...Option) Skill {
		return NewInspect(w, r.self, yardChest, o...)
	},
}

func TestAChestVisitPillarsOutOfAPit(t *testing.T) {
	t.Parallel()
	for name, visit := range chestVisits {
		for _, tc := range []struct{ depth, side int32 }{{2, 1}, {3, 4}, {4, 4}, {3, 14}} {
			t.Run(fmt.Sprintf("%s_depth_%d_side_%d", name, tc.depth, tc.side), func(t *testing.T) {
				w, r, j := chestPit(t, tc.depth, tc.side)

				st, err := r.run(visit(w, r, WithScaffold(j)), 8000)

				if st != Done || err != nil {
					t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
				}
				if placed := w.count("cobblestone"); placed == 0 || len(j.All(0)) != placed {
					t.Errorf("%d blocks placed, %d recorded", placed, len(j.All(0)))
				}
			})
		}
	}
}

func TestAChestVisitSaysItIsInAPitItCannotLeave(t *testing.T) {
	t.Parallel()
	for name, visit := range chestVisits {
		t.Run(name, func(t *testing.T) {
			w, r, j := chestPit(t, 3, 4)
			r.give(1, idCobblestone, 0)

			st, err := r.run(visit(w, r, WithScaffold(j)), 8000)

			if st != Failed || !errors.Is(err, errShutInPit) || !errors.Is(err, errClimbNoBlocks) ||
				!strings.Contains(err.Error(), "getting to the chest") {
				t.Fatalf("status %v, err %v", st, err)
			}
		})
	}
}

func TestAChestVisitBuildsNothingWhereThereIsNoPit(t *testing.T) {
	for name, visit := range chestVisits {
		t.Run(name, func(t *testing.T) {
			w, r, j := chestPit(t, 3, 4)
			w.fill("cobblestone", 3, -2, 3, 8, 0, 8)
			w.fill("air", 4, -2, 4, 7, 0, 7)
			built := w.count("cobblestone")

			st, err := r.run(visit(w, r, WithScaffold(j)), 8000)

			if st != Failed || errors.Is(err, errShutInPit) || !errors.Is(err, path.ErrNoPath) {
				t.Fatalf("status %v, err %v", st, err)
			}
			if w.count("cobblestone") != built || len(j.All(0)) != 0 {
				t.Errorf("%d blocks placed", w.count("cobblestone")-built)
			}
		})
	}
}

// A fight can move the unit part way up, and the visit starts over.
func TestAChestVisitInterruptedInItsClimbStillArrives(t *testing.T) {
	t.Parallel()
	for name, visit := range chestVisits {
		t.Run(name, func(t *testing.T) {
			w, r, j := chestPit(t, 4, 4)
			sk := visit(w, r, WithScaffold(j))
			for i := 0; w.count("cobblestone") == 0; i++ {
				if st, err := sk.Step(context.Background(), r); st != Running || i > 2000 {
					t.Fatalf("no block placed: status %v, err %v", st, err)
				}
			}
			sk.(interface{ Resume() }).Resume()

			if st, err := r.run(sk, 8000); st != Done || err != nil {
				t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
			}
		})
	}
}

// A unit given no record places nothing and fails as it did.
func TestAChestVisitWithNoRecordPlacesNothing(t *testing.T) {
	w, r, _ := chestPit(t, 3, 4)

	st, err := r.run(chestVisits["deposit"](w, r), 8000)

	if st != Failed || errors.Is(err, errShutInPit) || w.count("cobblestone") != 0 {
		t.Fatalf("status %v, err %v, %d placed", st, err, w.count("cobblestone"))
	}
}

// The one way up can be a ledge out in the middle of the floor, with the
// columns along the walls outnumbering the ones a unit may try.
func TestAWallSideFirstClimbStillFindsALedgeOutInTheOpen(t *testing.T) {
	t.Parallel()
	w := flatWorld(20)
	w.fill("air", 0, 1, 0, 19, 14, 19)
	w.fill("stone", 0, 1, 0, 15, 12, 0)
	w.fill("stone", 0, 1, 15, 15, 12, 15)
	w.fill("stone", 0, 1, 0, 0, 12, 15)
	w.fill("stone", 15, 1, 0, 15, 12, 15)
	w.fill("stone", 7, 3, 7, 8, 3, 8)
	r := newRig(t, w, feetAt(11, 1, 7))
	r.give(1, idCobblestone, 16)
	c := &climber{world: w, self: r.self, goal: protocol.BlockPos{7, 4, 7}, besideFirst: true}
	for i := 0; i < 3000; i++ {
		done, err := c.step(r)
		if err != nil {
			t.Fatalf("tick %d at %v: %v", i, r.Pose().Feet, err)
		}
		if done {
			return
		}
	}
	t.Fatalf("never got out, at %v", r.Pose().Feet)
}
