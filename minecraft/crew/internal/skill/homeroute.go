package skill

import (
	"math"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// A hop's search expands at most 4096 nodes, which a way round a long wall
// outruns. Raising that would cost every plan that fails, all in one tick, so
// only a trip about to be given up searches further, a slice each tick.
const (
	// homeRouteNodes bounds that search, and so the longest detour a walk home
	// finds. Ways round walls 120 blocks long take up to about 20000.
	homeRouteNodes = 32768
	// homeRouteSlice is how many nodes one tick may expand.
	homeRouteSlice = 256
	// homeRouteStride is how many moves of the route one hop covers: short
	// enough that an ordinary plan always reaches the end of it.
	homeRouteStride = 24
	// homeMaxRoutes is how many long searches for home itself a trip gets.
	homeMaxRoutes = 2
	// homeMaxStretches is how many long searches a trip gets while home is not
	// loaded, each for ground at the edge of what is.
	homeMaxStretches = 8
	// homeStretchGain is how much closer to home such ground must be than the
	// unit, and how much closer the unit must have got before it may search
	// again. Without it a unit shut in searches for ever, or walks back and
	// forth between two places on the edge of its view.
	homeStretchGain = homeHop
	// homeViewReach is the farthest ground can be loaded at the longest view
	// distance, so nothing farther out is worth reading.
	homeViewReach = 32 * 16
	// homeViewStep is how far apart the spots tried for that ground are.
	homeViewStep = 4
	// homeRouteHopTries is how often one hop of a route is walked before the
	// route is taken to be wrong. A knock or a missed jump fails one walk.
	homeRouteHopTries = 3
)

// homeRoute is the long way home, while it is being searched for or walked.
type homeRoute struct {
	search *path.Route
	plan   []protocol.BlockPos
	at     int
	// stretch marks a route that ends short of home, at the edge of what was
	// loaded, where ordinary hops take over again.
	stretch bool
	// others are the ground to search for in turn if this finds no way.
	others []protocol.BlockPos
	// reason is what the trip fails with if this comes to nothing.
	reason error
}

// lookFurther starts a long search in place of giving up, and says whether it
// did.
func (g *GoHome) lookFurther(p act.Pose, reason error) bool {
	if _, known := g.world.Block(protocol.BlockPos{g.home.X(), g.home.Y() - 1, g.home.Z()}); !known {
		return g.lookAhead(p, reason)
	}
	if g.routes >= homeMaxRoutes {
		return false
	}
	var goal protocol.BlockPos
	var found bool
	if g.noFloor() {
		goal, found = g.standIn(cellOf(p.Feet))
	} else {
		goal, found = g.homeGround(g.home.X(), g.home.Z())
	}
	if !found {
		return false
	}
	g.routes++
	g.search(p, goal, &homeRoute{reason: reason})
	return true
}

// lookAhead is lookFurther for a home that is not loaded: it searches for
// ground on the way there, at the edge of what is.
func (g *GoHome) lookAhead(p act.Pose, reason error) bool {
	d := g.fromHome(cellOf(p.Feet))
	if g.stretches >= homeMaxStretches || g.stretches > 0 && d > g.stretchFrom-homeStretchGain {
		return false
	}
	goals := g.frontier(cellOf(p.Feet))
	if len(goals) == 0 {
		return false
	}
	g.stretchFrom = d
	g.stretches++
	g.search(p, goals[0], &homeRoute{reason: reason, stretch: true, others: goals[1:]})
	return true
}

// search sets the trip looking for a way from where the unit stands to a cell.
func (g *GoHome) search(p act.Pose, goal protocol.BlockPos, r *homeRoute) {
	r.search = path.NewRoute(g.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), goal, homeRouteNodes)
	g.nav, g.hopFails, g.route = nil, 0, r
}

// fromHome is the ground distance from a cell to the home cell.
func (g *GoHome) fromHome(c protocol.BlockPos) float64 {
	return math.Hypot(float64(g.home.X()-c.X()), float64(g.home.Z()-c.Z()))
}

// frontier is the ground worth searching for when home is not loaded: the
// farthest loaded on the line home, then on a line to either side of it, which
// may be reached where the first cannot.
func (g *GoHome) frontier(feet protocol.BlockPos) (goals []protocol.BlockPos) {
	d := g.fromHome(feet)
	dx, dz := float64(g.home.X()-feet.X()), float64(g.home.Z()-feet.Z())
	for _, angle := range []float64{0, 45, -45} {
		sin, cos := math.Sincos(angle * math.Pi / 180)
		ux, uz := (dx*cos-dz*sin)/d, (dx*sin+dz*cos)/d
		for l := math.Min(d, homeViewReach); l >= homeStretchGain; l -= homeViewStep {
			c, found := groundNear(g.world, feet.X()+int32(math.Round(ux*l)), feet.Z()+int32(math.Round(uz*l)), feet.Y())
			if found && g.fromHome(c) <= d-homeStretchGain && g.openGround(c) {
				goals = append(goals, c)
				break
			}
		}
	}
	return goals
}

// openGround says the cells on all four sides can be stood on about level with
// this one, which a lip over a drop, a narrow hole and the water's edge are
// not.
func (g *GoHome) openGround(c protocol.BlockPos) bool {
	for _, side := range [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		n, found := groundNear(g.world, c.X()+side[0], c.Z()+side[1], c.Y())
		if !found || abs32(n.Y()-c.Y()) > 1 {
			return false
		}
	}
	return true
}

// routeHop is the next hop along the route. ok is false while the search is
// still running, and err says it found no way.
func (g *GoHome) routeHop(p act.Pose) (goal protocol.BlockPos, final, ok bool, err error) {
	r := g.route
	if r.search != nil {
		plan, over, err := r.search.Step(homeRouteSlice)
		if err != nil && len(r.others) > 0 && g.stretches < homeMaxStretches {
			next := r.others[0]
			r.others = r.others[1:]
			g.stretches++
			g.search(p, next, r)
			return goal, false, false, nil
		}
		if !over || err != nil {
			return goal, false, false, err
		}
		r.plan, r.search = plan, nil
	} else if at := r.plan[r.at]; math.Hypot(float64(p.Feet.X())-float64(at.X()), float64(p.Feet.Z())-float64(at.Z())) > 2*homeHop {
		// No walk strays this far: the unit died and came back elsewhere.
		g.Resume()
		return goal, false, false, nil
	}
	// at moves on only when a hop is finished, so a failed one is tried again.
	next := r.next()
	return r.plan[next], next == len(r.plan)-1 && !r.stretch, true, nil
}

// advance records that the hop under way is finished.
func (g *GoHome) advance() {
	r := g.route
	r.at = r.next()
	if r.stretch && r.at == len(r.plan)-1 {
		// Ordinary hops carry on from here, as at the start of a trip.
		g.route = nil
		g.measured, g.idleHops = false, 0
	}
}

// next is where the hop under way, or about to start, ends.
func (r *homeRoute) next() int { return min(r.at+homeRouteStride, len(r.plan)-1) }
