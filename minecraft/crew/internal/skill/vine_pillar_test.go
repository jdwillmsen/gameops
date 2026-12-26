package skill

import "testing"

// In a vine's cell the server answers a jump with a climb that lasts only as
// long as the jump is held, so one press never clears the block to be placed.

func TestFellPillarsUpThroughVines(t *testing.T) {
	t.Parallel()
	w := oak(7)
	for x := int32(treeX - 1); x <= treeX+1; x++ {
		for z := int32(treeZ - 1); z <= treeZ+1; z++ {
			for y := int32(1); y <= 4; y++ {
				if x != treeX || z != treeZ {
					w.fill("vine", x, y, z, x, y, z)
				}
			}
		}
	}
	r := fellRig(t, w, 3)
	if st, err := r.run(newFell(w, r, 7), 4000); st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.placed == 0 || r.have("oak_log") != 7 {
		t.Errorf("placed %d blocks and holds %d logs, want a pillar and all 7", r.placed, r.have("oak_log"))
	}
}

func TestGoHomePillarsOutOfAPitFullOfVines(t *testing.T) {
	t.Parallel()
	w, r, j := pit(t, 3, 1)
	w.fill("vine", 4, -2, 4, 4, 0, 4)
	if st, err := goHomeFrom(w, r, j); st != Done || err != nil {
		t.Fatalf("status %v, err %v, at %v", st, err, r.Pose().Feet)
	}
	if r.placed == 0 {
		t.Error("no pillar was built")
	}
}
