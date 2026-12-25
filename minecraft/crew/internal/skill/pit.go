package skill

import (
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// roamFar is how far a unit must be able to get for where it is not to count as
// shut in.
const roamFar = 16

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
// a base. Every side it cannot pass must be ground at least two blocks thick
// where the unit stands, with nothing built on top of it.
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
				if dy <= 1 {
					behind, known := world.Block(protocol.BlockPos{x + d[0], c.Y() + dy, z + d[1]})
					if known && path.Passable(behind) {
						return false
					}
				}
				walled = true
			}
		}
	}
	return walled
}
