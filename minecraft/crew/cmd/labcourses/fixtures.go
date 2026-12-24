package main

// The chests the field test's gather, fell and haul cases deposit into. Left
// alone they fill up over runs and the cases start failing for that instead.
var depositChests = [][3]int{
	{160, ground + 1, -440}, {164, ground + 1, -440}, {168, ground + 1, -440}, {-388, ground + 1, -398},
}

const chestSlots = 27

// fixtureCell is one cell the field test uses up.
type fixtureCell struct {
	g     grid
	i, j  int
	top   int
	build func(*builder, grid, int, int)
}

func fixtureCells() []fixtureCell {
	felled := func(plant func(*builder, grid, int, int)) func(*builder, grid, int, int) {
		return func(b *builder, g grid, i, j int) {
			soil(b, g, i, j)
			plant(b, g, i, j)
			lightsAround(b, g, i, j)
		}
	}
	return []fixtureCell{
		{groundsGrid, 0, 0, ground + 32, grove},
		{groundsGrid, 1, 0, ground + 32, quarry},
		{treesGrid, 0, 0, ground + treeClear, felled(fixedOaks)},
		{treesGrid, 0, 1, ground + treeClear, felled(denseOaks)},
	}
}

// buildFixtures puts back only what the field test mines and fells, so it can
// be run before and after every test without rebuilding whole fields.
func buildFixtures(b *builder) {
	for _, c := range fixtureCells() {
		x, z := c.g.cellAt(c.i, c.j)
		b.fill(x+1, ground+1, z+1, x+c.g.cell-2, c.top, z+c.g.cell-2, "air")
		c.build(b, c.g, c.i, c.j)
		clearEntities(b, c.g, c.i, c.j, "item")
	}
	for _, p := range depositChests {
		for slot := range chestSlots {
			b.raw("replaceitem block %d %d %d slot.container %d air", p[0], p[1], p[2], slot)
		}
	}
}

func fixturesAreas() []box {
	// One box round each field's cells and chests: the world allows only ten
	// ticking areas, and others may hold some.
	spans := map[int]box{}
	cover := func(x0, z0, x1, z1 int) {
		side := 0
		if x0 >= 0 {
			side = 1
		}
		s, ok := spans[side]
		if !ok {
			s = box{x0, z0, x1, z1}
		}
		spans[side] = box{min(s.x0, x0), min(s.z0, z0), max(s.x1, x1), max(s.z1, z1)}
	}
	for _, c := range fixtureCells() {
		x, z := c.g.cellAt(c.i, c.j)
		cover(x, z, x+c.g.cell-1, z+c.g.cell-1)
	}
	for _, p := range depositChests {
		cover(p[0], p[2], p[0], p[2])
	}
	return append(tickingAreas(spans[0]), tickingAreas(spans[1])...)
}
