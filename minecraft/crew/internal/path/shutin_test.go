package path

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// pit is open ground with a three deep hole over x and z 18 to 22.
func pit() world {
	w := flat(40)
	for x := int32(17); x <= 23; x++ {
		for z := int32(17); z <= 23; z++ {
			for y := int32(-3); y < 0; y++ {
				w[protocol.BlockPos{x, y, z}] = "stone"
			}
		}
	}
	for x := int32(18); x <= 22; x++ {
		for z := int32(18); z <= 22; z++ {
			for y := int32(-2); y <= 0; y++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
	return w
}

func TestShutInAtTheBottomOfAPitButNotOnOpenGround(t *testing.T) {
	if ShutIn(flat(40), 20.5, 1, 20.5) {
		t.Error("open ground reads as shut in")
	}
	if !ShutIn(pit(), 20.5, -2, 20.5) {
		t.Error("the bottom of a three deep pit does not read as shut in")
	}
}

func TestShutInNotUpOnAPlatform(t *testing.T) {
	w := flat(20)
	for x := int32(8); x <= 10; x++ {
		for z := int32(8); z <= 10; z++ {
			for y := int32(1); y <= 4; y++ {
				w[protocol.BlockPos{x, y, z}] = "stone"
			}
		}
	}
	if ShutIn(w, 9.5, 5, 9.5) {
		t.Error("a platform with open air all round reads as shut in")
	}
}

func TestShutInNotBesideWhatItCannotKnow(t *testing.T) {
	for _, gone := range []int32{-2, -1} {
		w := pit()
		delete(w, protocol.BlockPos{23, gone, 20})
		if ShutIn(w, 20.5, -2, 20.5) {
			t.Errorf("shut in although a side's block at y %d is unknown", gone)
		}
	}
}

// A walled corridor longer than the flood goes, with a step up just past the
// last cell it takes, which alone would pass for a wall.
func TestShutInNotWithMoreRoomThanAPit(t *testing.T) {
	w := world{}
	for x := int32(-1); x <= shutInCells+10; x++ {
		for z := int32(-1); z <= 1; z++ {
			for y := int32(0); y <= 4; y++ {
				name := "stone"
				if z == 0 && y > 0 && x >= 0 && x < shutInCells+10 {
					name = "air"
				}
				w[protocol.BlockPos{x, y, z}] = name
			}
		}
	}
	w[protocol.BlockPos{shutInCells, 1, 0}] = "stone"
	if ShutIn(w, 0.5, 1, 0.5) {
		t.Error("a corridor longer than a pit reads as shut in")
	}
}

// A walled strip of ground with a trench across it: the far side is two blocks
// up from the trench floor and can only be leapt to.
func TestShutInNotWithAWayToLeapOut(t *testing.T) {
	w := flat(20)
	for x := int32(0); x < 20; x++ {
		for _, z := range []int32{7, 9} {
			for y := int32(1); y <= 3; y++ {
				w[protocol.BlockPos{x, y, z}] = "stone"
			}
		}
	}
	for y := int32(1); y <= 3; y++ {
		w[protocol.BlockPos{2, y, 8}] = "stone"
	}
	w[protocol.BlockPos{6, 0, 8}], w[protocol.BlockPos{6, -1, 8}] = "air", "air"
	w[protocol.BlockPos{6, -2, 8}] = "stone"
	w[protocol.BlockPos{7, -1, 8}] = "stone"
	for _, side := range []int32{7, 9} {
		w[protocol.BlockPos{6, -1, side}], w[protocol.BlockPos{6, 0, side}] = "stone", "stone"
	}
	if ShutIn(w, 4.5, 1, 8.5) {
		t.Error("a unit that can leap a trench reads as shut in")
	}
}
