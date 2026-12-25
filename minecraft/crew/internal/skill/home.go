package skill

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

const (
	// homeHop is the longest single walk toward home. The planner reads loaded
	// blocks only and the server streams chunks near the unit, so a hop stays
	// well inside what the unit has loaded.
	homeHop = 32
	// homeStallTicks is how long the unit waits for ground to load before it
	// gives up: a respawn at the world spawn starts with few chunks, and they
	// arrive over seconds.
	homeStallTicks = 400
	// homeMaxHopFails is how many hops in a row may fail to plan or to walk
	// before the trip is abandoned.
	homeMaxHopFails = 6
	// homeLevel is how far above or below the home cell's floor still counts
	// as home.
	homeLevel = 3
	// homeNear is how far from a home cell with no floor the unit may stand
	// instead.
	homeNear = 8
	// homeStandDrop is how far below home a stand-in may be. Deeper is the
	// floor or a ledge of the hole, which the unit may not climb out of.
	homeStandDrop = 1
	// homeGain is how much closer a hop off the straight line must bring the
	// unit, so detours cannot walk it back and forth.
	homeGain = 4
	// homeStep is the least a finished hop must better the unit's closest
	// approach by to count as headway.
	homeStep = 1
	// homeMaxClimbs bounds the pillars one trip builds.
	homeMaxClimbs = 2
)

var (
	errHomeNoGround = errors.New("no loaded ground toward home")
	errHomeStuck    = errors.New("could not make headway toward home")
	errHomeNoFloor  = errors.New("the home cell has no floor and no ground near it can be reached")
)

// GoHome walks the unit back to a cell by hops over loaded ground, a hop at a
// time, for a unit that came back at the world spawn far from its base. It
// waits for chunks to load when the ground ahead is unknown, tries shorter
// hops when a long one cannot be planned. When those run out it searches for a
// long way round, and gives up only if that fails too.
type GoHome struct {
	world  path.Blocks
	self   func() belief.Snapshot
	home   protocol.BlockPos
	within float64

	nav      *navigator
	final    bool
	stalled  int
	hopFails int
	goal     protocol.BlockPos
	// nearest is the closest to home a finished hop has left the unit, and
	// idleHops how many have finished since that improved. measured says
	// nearest holds a distance, which may well be zero.
	nearest  float64
	measured bool
	idleHops int
	// noStandIn keeps to the cell itself, for a trip whose caller only needs to
	// get near it and would start over from a stand-in that is not.
	noStandIn bool
	// unreached are stand-ins for a floorless home cell that could not be
	// walked to.
	unreached map[protocol.BlockPos]bool
	// blocked is the first goal of a run of failed hops, the longest and most
	// homeward of them, so the one a trapped unit climbs toward.
	blocked protocol.BlockPos
	cl      *climber
	climbs  int
	// climbFail is the failure the trip ends with if the climb comes to nothing.
	climbFail error
	// journal records a climb's blocks, so they are taken down again. A trip
	// without one never places any.
	journal *scaffold.Journal
	log     Logger
	// route is the long way round, once ordinary hops have failed, and routes
	// how many the trip has looked for.
	route  *homeRoute
	routes int
}

// NewGoHome is done when the unit stands within a distance of the home cell,
// measured on the ground plane. Given WithScaffold, a unit that no walk gets
// any further pillars out of a pit it is shut in.
func NewGoHome(world path.Blocks, self func() belief.Snapshot, home protocol.BlockPos, within float64, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &GoHome{world: world, self: self, home: home, within: within, journal: o.scaffold, log: o.log}
}

func (g *GoHome) Name() string { return "go_home" }

func (g *GoHome) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if !s.PositionKnown {
		return errors.New("the unit's position is not known yet")
	}
	return nil
}

// Resume plans afresh after a fight: the unit has moved since the plan.
func (g *GoHome) Resume() {
	g.measured, g.idleHops = false, 0
	// The fight moved the unit off its column; what it built is recorded.
	if g.cl != nil {
		// A climb interrupted before its first block is not one spent.
		if g.cl.built == 0 && !g.cl.placed {
			g.climbs--
		}
		g.cl = nil
	}
	// A route starts where the unit was, so it is dropped, not resumed.
	if g.route != nil {
		g.route, g.nav = nil, nil
	}
	g.hopFails, g.routes = 0, 0
	if g.nav != nil {
		g.nav.resume()
	}
}

// headway records where a finished hop left the unit and says whether the trip
// is still getting anywhere. A hop can end without bringing the unit closer, as
// one does whose goal it already all but stands on, and those alone would walk
// it along a wall for ever.
func (g *GoHome) headway(p act.Pose) bool {
	d := math.Hypot(float64(p.Feet.X())-float64(g.home.X())-0.5, float64(p.Feet.Z())-float64(g.home.Z())-0.5)
	// Further off than two hops is no walk's doing: the unit died and came back
	// elsewhere, which resumes nothing.
	if !g.measured || d <= g.nearest-homeStep || d > g.nearest+2*homeHop {
		g.nearest, g.measured, g.idleHops = d, true, 0
		return true
	}
	g.idleHops++
	return g.idleHops < homeMaxHopFails
}

// AtHome says whether the feet stand within a distance of the cell, on the
// ground plane and within a few levels.
func AtHome(feet [3]float32, home protocol.BlockPos, within float64) bool {
	dx := float64(feet[0]) - (float64(home.X()) + 0.5)
	dz := float64(feet[2]) - (float64(home.Z()) + 0.5)
	return math.Hypot(dx, dz) <= within && math.Abs(float64(feet[1])-float64(home.Y())) <= homeLevel
}

func (g *GoHome) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	if err := overworld(g.self()); err != nil {
		return Failed, err
	}
	p := a.Pose()
	if AtHome(p.Feet, g.home, g.within) {
		return Done, nil
	}
	if g.cl != nil {
		return g.climb(a)
	}
	if g.nav == nil && g.route != nil {
		goal, final, ok, err := g.routeHop(p)
		if err != nil {
			return Failed, fmt.Errorf("%w; no way round within %d nodes: %w", g.route.reason, homeRouteNodes, err)
		}
		if !ok {
			return g.idle(a)
		}
		g.goal = goal
		g.nav, g.final = newNavigator(g.world, goal, arriveSlack), final
	}
	if g.nav == nil {
		goal, final, ok := g.nextHop(p)
		if !ok {
			// Ground that is not loaded yet arrives with time; send idle inputs
			// until it does.
			if g.stalled++; g.stalled >= homeStallTicks {
				if g.noFloor() {
					return Failed, errHomeNoFloor
				}
				return Failed, errHomeNoGround
			}
			return g.idle(a)
		}
		g.goal = goal
		g.nav, g.final = newNavigator(g.world, goal, arriveSlack), final
	}
	st, err := g.nav.step(a)
	var te tickError
	if errors.As(err, &te) {
		return Failed, te.err
	}
	switch st {
	case Running:
		g.stalled = 0
		return Running, nil
	case Done:
		g.nav, g.hopFails, g.stalled = nil, 0, 0
		if g.final {
			return Done, nil
		}
		// A route leads away from home for stretches, which is not being stuck.
		if g.route == nil && !g.headway(a.Pose()) {
			return g.stuck(a, fmt.Errorf("%w: %d walks in a row brought it no closer", errHomeStuck, g.idleHops))
		}
		return g.idle(a)
	}
	g.nav = nil
	if g.route != nil {
		// The world no longer matches the route.
		reason := g.route.reason
		g.route = nil
		return g.stuck(a, fmt.Errorf("%w; the long way: %w", reason, err))
	}
	noFloor := g.noFloor()
	if g.final && noFloor {
		if g.unreached == nil {
			g.unreached = map[protocol.BlockPos]bool{}
		}
		g.unreached[g.goal] = true
	}
	if g.hopFails == 0 {
		g.blocked = g.goal
	}
	if g.hopFails++; g.hopFails >= homeMaxHopFails {
		reason := errHomeStuck
		if noFloor {
			reason = errHomeNoFloor
		}
		return g.stuck(a, fmt.Errorf("%w: %v", reason, err))
	}
	return g.idle(a)
}

// stuck is a trip that ordinary hops will take no further: a unit shut in a pit
// pillars out and goes on, any other looks for a long way round, and with
// neither the trip fails with why.
func (g *GoHome) stuck(a Actuator, reason error) (Status, error) {
	if g.journal == nil || g.climbs >= homeMaxClimbs || !inPit(g.world, a.Pose().Feet) {
		if g.lookFurther(a.Pose(), reason) {
			return g.idle(a)
		}
		return Failed, reason
	}
	// Refused whole, as a pillar cut short gets the unit nowhere.
	if g.journal.AwayRoom() < climbMax {
		if g.log != nil {
			g.log.Info("climb_refused", map[string]any{"error": scaffold.ErrAwayFull.Error()})
		}
		return Failed, fmt.Errorf("%w: %w", reason, scaffold.ErrAwayFull)
	}
	g.startClimb(reason)
	return g.idle(a)
}

func (g *GoHome) startClimb(reason error) {
	g.climbs++
	g.climbFail = reason
	dim := g.self().Dimension
	goal := g.blocked
	if goal == (protocol.BlockPos{}) {
		// No hop has failed to say where the walk was cut off.
		goal = g.home
	}
	g.cl = &climber{world: g.world, self: g.self, goal: goal, log: g.log, besideFirst: true,
		record: func(c protocol.BlockPos, name string) error { return g.journal.AddAway(dim, c, name) }}
}

// climb pillars the unit up until it can walk on, and plans the trip afresh
// from there.
func (g *GoHome) climb(a Actuator) (Status, error) {
	done, err := g.cl.step(a)
	switch {
	case err != nil:
		return Failed, fmt.Errorf("%w: climbing out: %w", g.climbFail, err)
	case done:
		g.cl, g.hopFails, g.stalled = nil, 0, 0
		g.measured, g.idleHops = false, 0
		return g.idle(a)
	}
	return Running, nil
}

func (g *GoHome) idle(a Actuator) (Status, error) {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return Failed, err
	}
	return Running, nil
}

// nextHop picks the next standing spot: the home cell itself once it is within
// a hop and its ground is loaded, ground beside it when the cell has lost its
// floor, else a spot toward it. Each failed hop in a row shortens the next, so
// a cliff across the line is sidestepped by a shorter walk, and a line with no
// ground at all, as over a lake, is left for one to either side.
func (g *GoHome) nextHop(p act.Pose) (goal protocol.BlockPos, final, ok bool) {
	feet := cellOf(p.Feet)
	dx, dz := float64(g.home.X()-feet.X()), float64(g.home.Z()-feet.Z())
	d := math.Hypot(dx, dz)
	// Reaching past a hop by the stand-in radius keeps the last hop toward a
	// dug-out cell from landing in the hole.
	if d <= homeHop+homeNear {
		if g.noFloor() {
			c, found := g.standIn(feet)
			return c, found, found
		}
		// Ground in the home column that is a ledge far above or below the home
		// cell is not home: reaching it would end the trip without arriving.
		if c, found := g.homeGround(g.home.X(), g.home.Z()); found && d <= homeHop && g.hopFails == 0 {
			return c, true, true
		}
	}
	fracs := []float64{1, 0.75, 0.5, 0.25}
	angles := []float64{0}
	if d > homeHop {
		angles = []float64{0, 30, -30, 60, -60}
	}
	for _, angle := range angles {
		sin, cos := math.Sincos(angle * math.Pi / 180)
		ux, uz := (dx*cos-dz*sin)/d, (dx*sin+dz*cos)/d
		for _, frac := range fracs[min(g.hopFails, len(fracs)-1):] {
			l := math.Min(homeHop, d) * frac
			x := feet.X() + int32(math.Round(ux*l))
			z := feet.Z() + int32(math.Round(uz*l))
			if angle != 0 && math.Hypot(float64(g.home.X()-x), float64(g.home.Z()-z)) > d-homeGain {
				continue
			}
			// A hop that rounds to the cell the unit stands in goes nowhere, and
			// would only reset the failure count.
			if c, found := groundNear(g.world, x, z, feet.Y()); found && (c.X() != feet.X() || c.Z() != feet.Z()) {
				return c, false, true
			}
		}
	}
	return protocol.BlockPos{}, false, false
}

// homeGround is the ground of a column at a level that counts as home.
func (g *GoHome) homeGround(x, z int32) (protocol.BlockPos, bool) {
	c, found := groundNear(g.world, x, z, g.home.Y())
	return c, found && abs32(c.Y()-g.home.Y()) <= homeLevel
}

// noFloor says the home column has loaded and holds no ground at home's level,
// as when it has been dug out.
func (g *GoHome) noFloor() bool {
	if g.noStandIn {
		return false
	}
	if _, known := g.world.Block(protocol.BlockPos{g.home.X(), g.home.Y() - 1, g.home.Z()}); !known {
		return false
	}
	c, found := g.homeGround(g.home.X(), g.home.Z())
	// Ground further down the home column is the bottom or a ledge of a hole.
	return !found || g.home.Y()-c.Y() > homeStandDrop
}

// standIn is the untried ground within homeNear of a floorless home cell that
// is closest to its height, then to the cell, then to the unit.
func (g *GoHome) standIn(feet protocol.BlockPos) (best protocol.BlockPos, ok bool) {
	bestRise, bestHome, bestUnit := int32(math.MaxInt32), math.Inf(1), math.Inf(1)
	for dx := int32(-homeNear); dx <= homeNear; dx++ {
		for dz := int32(-homeNear); dz <= homeNear; dz++ {
			home := math.Hypot(float64(dx), float64(dz))
			if home > homeNear {
				continue
			}
			c, found := g.homeGround(g.home.X()+dx, g.home.Z()+dz)
			if !found || g.unreached[c] || g.home.Y()-c.Y() > homeStandDrop {
				continue
			}
			rise := abs32(c.Y() - g.home.Y())
			unit := math.Hypot(float64(c.X()-feet.X()), float64(c.Z()-feet.Z()))
			if rise < bestRise || rise == bestRise && (home < bestHome || home == bestHome && unit < bestUnit) {
				best, ok, bestRise, bestHome, bestUnit = c, true, rise, home, unit
			}
		}
	}
	return best, ok
}

// groundNear is the standable cell in a loaded column nearest the height y0,
// within the band explore scans; unloaded cells are never read as ground.
func groundNear(world path.Blocks, x, z, y0 int32) (protocol.BlockPos, bool) {
	for d := int32(0); d <= scanBelow+scanAbove; d++ {
		for _, y := range [2]int32{y0 + d, y0 - d} {
			if d == 0 && y != y0 {
				continue
			}
			if y < y0-scanBelow || y > y0+scanAbove {
				continue
			}
			below, known := world.Block(protocol.BlockPos{x, y - 1, z})
			if !known || path.Passable(below) {
				continue
			}
			if c := (protocol.BlockPos{x, y, z}); path.Standable(world, c) {
				return c, true
			}
		}
	}
	return protocol.BlockPos{}, false
}
