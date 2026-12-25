package skill

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// stockChest fills the materials chest with every block the cells ask for, and
// scaffolding to reach them with.
func stockChest(r *rig, cells []BuildCell) {
	need := map[string]int{"netherrack": 640}
	for _, c := range cells {
		need[blueprint.Item(c.Block)]++
	}
	slot := 0
	for _, name := range slices.Sorted(maps.Keys(need)) {
		var id int32
		for _, e := range itemTable {
			if e.Name == "minecraft:"+name {
				id = int32(e.RuntimeID)
			}
		}
		for n := need[name]; n > 0; n -= 64 {
			r.chest[slot] = slotStack{id, min(n, 64), int32(500 + slot)}
			slot++
		}
	}
}

// The two tallest buildings need both pillars and their own ladders, so they are
// stamped whole, by a survival unit, at every rotation.
func TestBuildStampsTheTallBlueprintsWholeAtEveryRotation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"two_storey_house", "lighthouse"} {
		bp, err := blueprint.LoadFS(blueprints.Files, name+".json")
		if err != nil {
			t.Fatal(err)
		}
		for _, rotation := range []int{0, 90, 180, 270} {
			t.Run(fmt.Sprintf("%s turned %d", name, rotation), func(t *testing.T) {
				t.Parallel()
				w := simWorld{}
				w.platform(0, 27, 0, 27)
				w.fill("air", 0, 7, 0, 27, 29, 27)
				w[chestPos] = "chest"
				cw := clickWorld{w, map[protocol.BlockPos]map[string]any{}}
				r := newRig(t, w, feetAt(1, 1, 1))
				// A ladder's wall is one of its states, which the unit has to
				// collide with as it does on a server.
				r.Actuator = act.New(r, 1, act.Pose{Feet: feetAt(1, 1, 1), OnGround: true}, path.NewSolid(cw))
				r.Actuator.ItemNames(itemTable)
				cells := BlueprintCells(bp, protocol.BlockPos{9, 1, 9}, rotation)
				stockChest(r, cells)
				readBack(r, cw, w, cells, func(BuildCell) {})
				chest := chestPos
				b := NewBuild(cw, r.self, BuildSpec{Cells: cells, Materials: &chest}, WithScaffold(record(t)))
				if st, err := r.run(b, 40000); st != Done || err != nil {
					t.Fatalf("status %v, err %v, report %+v", st, err, b.Report())
				}
				rep := b.Report()
				if rep.Placed != rep.Total || rep.ScaffoldLeft != 0 || w.count("netherrack") != 0 {
					t.Errorf("report %+v, %d netherrack left", rep, w.count("netherrack"))
				}
			})
		}
	}
}
