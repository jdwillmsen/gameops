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
	// homeMaxRoutes is how many long searches a trip gets.
	homeMaxRoutes = 2
	// homeRouteHopTries is how often one hop of a route is walked before the
	// route is taken to be wrong. A knock or a missed jump fails one walk.
	homeRouteHopTries = 3
)

// homeRoute is the long way home, while it is being searched for or walked.
type homeRoute struct {
	search *path.Route
	plan   []protocol.BlockPos
	at     int
	// reason is what the trip fails with if this comes to nothing.
	reason error
}

// lookFurther starts a long search in place of giving up, and says whether it
// did.
func (g *GoHome) lookFurther(p act.Pose, reason error) bool {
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
	g.nav, g.hopFails = nil, 0
	g.route = &homeRoute{search: path.NewRoute(g.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), goal, homeRouteNodes), reason: reason}
	return true
}

// routeHop is the next hop along the route. ok is false while the search is
// still running, and err says it found no way.
func (g *GoHome) routeHop(p act.Pose) (goal protocol.BlockPos, final, ok bool, err error) {
	r := g.route
	if r.search != nil {
		plan, over, err := r.search.Step(homeRouteSlice)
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
	return r.plan[next], next == len(r.plan)-1, true, nil
}

// next is where the hop under way, or about to start, ends.
func (r *homeRoute) next() int { return min(r.at+homeRouteStride, len(r.plan)-1) }
