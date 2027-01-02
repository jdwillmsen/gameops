package skill

import (
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// manyDropStands is a raised pool with extra columns on the ground round it,
// so a pour has more dry spots than one tick is allowed to search.
func manyDropStands() (simWorld, []BuildCell, protocol.BlockPos) {
	w := flatWorld(40)
	w.fill("air", 0, 1, 0, 39, 16, 39)
	const (
		x0, z0 = int32(12), int32(12)
		sx, sz = int32(9), int32(9)
		elev   = int32(4)
		depth  = int32(1)
		rim    = int32(1)
		thick  = int32(1)
	)
	var solid, water []BuildCell
	add := func(y, x, z int32) {
		p := protocol.BlockPos{x, y, z}
		solid = append(solid, BuildCell{Pos: p, Block: "stone"})
		w[p] = "stone"
	}
	for y := int32(1); y <= elev+rim; y++ {
		for x := x0 - thick; x < x0+sx+thick; x++ {
			for z := z0 - thick; z < z0+sz+thick; z++ {
				inside := x >= x0 && x < x0+sx && z >= z0 && z < z0+sz
				switch {
				case y <= elev:
					add(y, x, z)
				case inside:
					if y <= elev+depth {
						water = append(water, BuildCell{Pos: protocol.BlockPos{x, y, z}, Block: "water"})
					}
				default:
					add(y, x, z)
				}
			}
		}
	}
	for x := int32(6); x <= 10; x++ {
		for z := int32(6); z <= 18; z++ {
			if (x+z)%2 == 0 {
				w[protocol.BlockPos{x, 1, z}] = "stone"
			}
		}
	}
	return w, append(solid, water...), protocol.BlockPos{x0, elev + 1, z0}
}

func TestBuildDryStandBoundsFarSearches(t *testing.T) {
	w, cells, water := manyDropStands()
	cell := BuildCell{Pos: water, Block: "water"}
	filled := dry{w, map[protocol.BlockPos]bool{}}
	for _, c := range cells {
		if c.Block == "water" {
			filled.pool[c.Pos] = true
		}
	}
	r := creativeRig(t, w, 10.5, 1, 10.5)
	r.goCreative()
	pose := r.Pose()
	stands := standsBy(filled, cell.Pos, pose, stepOffApart)
	if len(stands) <= dryStandExtra+1 {
		t.Fatalf("stands %d, want more than %d so the bound is what stops the search", len(stands), dryStandExtra+1)
	}
	stand := stands[0]
	if _, err := path.FindFromPos(w, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), stand, 0); err != nil {
		t.Fatalf("nearest stand %v: no way there: %v", stand, err)
	}
	if _, err := path.Find(w, stand, cellOf(pose.Feet), 0); err == nil {
		t.Fatalf("nearest stand %v has a way back, want a drop", stand)
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells})
	start := time.Now()
	b.dryStand(cell, pose)
	took := time.Since(start)
	if b.standSearches > 2+2*dryStandExtra {
		t.Errorf("dryStand searched %d times, want at most %d", b.standSearches, 2+2*dryStandExtra)
	}
	if took > 50*time.Millisecond {
		t.Errorf("dryStand took %s, want under 50ms", took)
	}
}

type heldPose struct {
	Actuator
	pose act.Pose
}

func (h heldPose) Pose() act.Pose { return h.pose }

func TestBuildLastGapFallsBackWhenHeld(t *testing.T) {
	w := flatWorld(16)
	w.fill("air", 0, 1, 0, 15, 8, 15)
	top := protocol.BlockPos{8, 3, 8}
	w[protocol.BlockPos{8, 1, 8}] = "netherrack"
	w[protocol.BlockPos{8, 2, 8}] = "netherrack"
	r := creativeRig(t, w, 8, 3, 8)
	r.goCreative()
	pose := r.Pose()
	pose.Feet = mgl32.Vec3{8.5 + 0.2, 3, 8.5}
	pose.OnGround = true
	pose.Carry = mgl32.Vec2{}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{9, 3, 9}, Block: "water"}}})
	held := heldPose{Actuator: r, pose: pose}
	var st Status
	var err error
	ticks := 0
	for ticks = 0; ticks < 40*waitTicks; ticks++ {
		o := b.scaffoldStep(held, top, topArrive, bsTeardown)
		st, err = o.st, o.err
		if st != Running || b.stage == bsTeardown {
			break
		}
	}
	if st == Running && b.stage != bsTeardown {
		t.Fatalf("still running after %d ticks with the unit held in place, closing %d stage %v", ticks, b.closing, b.stage)
	}
	if ticks < waitTicks {
		t.Fatalf("gave up after %d ticks, want the last-gap step to run for %d first", ticks, waitTicks)
	}
	if st != Failed || err == nil {
		t.Fatalf("status %v err %v, want the navigator to give up", st, err)
	}
}

func TestBuildLastGapEndsUnderRepeatedNudges(t *testing.T) {
	w := flatWorld(16)
	w.fill("air", 0, 1, 0, 15, 8, 15)
	top := protocol.BlockPos{8, 3, 8}
	w[protocol.BlockPos{8, 1, 8}] = "netherrack"
	w[protocol.BlockPos{8, 2, 8}] = "netherrack"
	r := creativeRig(t, w, 8, 3, 8)
	r.goCreative()
	pose := r.Pose()
	pose.Feet = mgl32.Vec3{8.5 + 0.2, 3, 8.5}
	pose.OnGround = true
	pose.Carry = mgl32.Vec2{}
	b := NewBuild(w, r.self, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{9, 3, 9}, Block: "water"}}})
	for i := range 40 * waitTicks {
		// The server corrects the unit every other tick, so the last gap is
		// only open to a step half the time.
		held := heldPose{Actuator: r, pose: pose}
		if i%2 == 1 {
			held.pose.Carry = mgl32.Vec2{settledSpeed * 1.2, 0}
			held.pose.Feet[0] += 0.001
		}
		if o := b.scaffoldStep(held, top, topArrive, bsTeardown); o.st == Failed {
			return
		}
	}
	t.Fatalf("still running after %d steps of a unit nudged every other tick", 40*waitTicks)
}

func TestBuildGivenUpPillarFreesTheLastGap(t *testing.T) {
	b := NewBuild(flatWorld(4), nil, BuildSpec{Cells: []BuildCell{{Pos: protocol.BlockPos{1, 1, 1}, Block: "stone"}}})
	b.perch = &perch{up: true}
	b.closing = waitTicks
	b.abandonPerch()
	if b.closing != 0 {
		t.Errorf("closing %d after the pillar was given up, want 0 for the next walk", b.closing)
	}
}
