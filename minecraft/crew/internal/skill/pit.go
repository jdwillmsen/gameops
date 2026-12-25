package skill

import (
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// roamFar is how far a unit must be able to get for where it is not to count
	// as shut in.
	roamFar = 16
	// landRun is how far beyond a side the ground must carry on for the side to
	// be land rather than a wall.
	landRun = 4
)

// groundBlocks are what the sides of a hole in the land are made of. Anything
// else around a unit is taken for something somebody built.
var groundBlocks = []string{
	"andesite", "basalt", "bedrock", "blackstone", "blue_ice", "calcite", "clay", "coarse_dirt",
	"deepslate", "diorite", "dirt", "dirt_with_roots", "dripstone_block", "end_stone", "flowing_lava",
	"flowing_water", "granite", "grass_block", "gravel", "hardened_clay", "ice", "lava", "magma",
	"moss_block", "mud", "mycelium", "netherrack", "obsidian", "packed_ice", "podzol", "red_sand",
	"red_sandstone", "rooted_dirt", "sand", "sandstone", "snow", "soul_sand", "soul_soil", "stone",
	"tuff", "water",
}

func isGround(name string) bool {
	return slices.Contains(groundBlocks, name) || strings.HasSuffix(name, "_ore") || strings.HasSuffix(name, "terracotta") && !strings.Contains(name, "glazed")
}

// inPit says the unit is shut in by the land itself, the one case it may pillar
// out of: climbing from anywhere else could take it over a fence or the wall of
// a base. Every side it cannot pass must be ground with nothing built on it,
// and the land beyond it must carry on, dropping no faster than a block a block.
func inPit(world path.Blocks, feet mgl32.Vec3) bool {
	cells, far := path.Roam(world, feet.X(), feet.Y(), feet.Z(), roamFar)
	if far {
		return false
	}
	reached := map[protocol.BlockPos]bool{}
	for _, c := range cells {
		reached[c] = true
	}
	walled := false
	for _, c := range cells {
		for _, d := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			x, z := c.X()+d[0], c.Z()+d[1]
			if slices.ContainsFunc([]int32{1, 0, -1, -2, -3}, func(dy int32) bool { return reached[protocol.BlockPos{x, c.Y() + dy, z}] }) {
				continue
			}
			top, solid := int32(0), false
			for dy := int32(0); dy <= climbMax+1; dy++ {
				name, known := world.Block(protocol.BlockPos{x, c.Y() + dy, z})
				if !known {
					break
				}
				if path.Passable(name) {
					// A gap at the feet may still have a wall over it.
					if dy == 0 {
						continue
					}
					break
				}
				if !isGround(name) {
					return false
				}
				top, solid = c.Y()+dy, true
			}
			if !solid {
				continue
			}
			if !landCarriesOn(world, protocol.BlockPos{x, top, z}, d) {
				return false
			}
			walled = true
		}
	}
	return walled
}

// landCarriesOn says whether the ground goes on beyond the top of a side. The
// top of a wall falls away to whatever it was built on.
func landCarriesOn(world path.Blocks, top protocol.BlockPos, d [2]int32) bool {
	y := top.Y()
	for k := int32(1); k <= landRun; k++ {
		x, z := top.X()+k*d[0], top.Z()+k*d[1]
		name, known := world.Block(protocol.BlockPos{x, y - 1, z})
		if !known {
			return true
		}
		if path.Passable(name) || !isGround(name) {
			return false
		}
		y--
		for up := 0; up <= climbMax; up++ {
			name, known := world.Block(protocol.BlockPos{x, y + 1, z})
			if !known || path.Passable(name) || !isGround(name) {
				break
			}
			y++
		}
	}
	return true
}
