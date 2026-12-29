package skill

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// off the planned segment by this much means the server moved the unit.
	offCourse = 0.5
	// close enough to a waypoint to aim at the next.
	waypointReach = 0.5
	// A step-up must be started this far from the step's centre: the spike's
	// takeoffs landed cleanly from there, and a takeoff after the wall has
	// already stopped the unit was corrected.
	jumpReach = 1.5
	// A jump over a gap is taken between these distances of the far cell's
	// centre: any earlier the unit has too little speed to clear it, any later
	// it has walked off the edge.
	leapReach = 1.75
	leapPast  = 1.4
	// The unit lines up this closely with the takeoff cell before a leap.
	leapLineUp = 0.25
	// Braking this far from the last waypoint leaves the unit's leftover
	// momentum to carry it onto the waypoint.
	brakeDistance = 0.4
	// ladderTicksPerBlock covers the slide down, the slower way along a ladder.
	ladderTicksPerBlock = 8
	// holdTicks bounds the wait for a slide down the longest ladder a plan
	// takes, so a unit caught up there is not left waiting for ever.
	holdTicks = 32 * ladderTicksPerBlock
	// A level mismatch tolerated at a waypoint, in blocks.
	levelSlack = 0.3
	// What a grounded unit rises onto without a jump; a jump is only worth
	// starting for a waypoint further up.
	stepUp        = 0.6
	maxNoGain     = 3
	maxLeapMisses = 3
	gainEpsilon   = 0.25
	// planSlice is how many nodes of a route search one tick may expand, about
	// a fifth of a tick's time. A walk over open ground needs far fewer, and so
	// plans in one.
	planSlice = 512
	// maxPlanRestarts is how often a plan is started again for a unit moved
	// from where it was being planned. One that keeps being moved, as in
	// flowing water, then plans at once.
	maxPlanRestarts = 2
	// planKeep is how far a goal may move from a walk that is still planning,
	// or has barely been walked, and leave it in place.
	planKeep = 8
)

// errMissedJump ends a walk that has had all the falls it may at one jump.
var errMissedJump = errors.New("missed a jump")

var errRiskyWay = errors.New("the only way there leaps or drops too far")

// navigator walks a planned path. Mine and deposit embed one to get to their
// work.
type navigator struct {
	world  path.Blocks
	goal   protocol.BlockPos
	within float64

	plan []protocol.BlockPos
	idx  int
	// planner is the search for the next plan, while it runs over several ticks.
	planner *path.Planner
	// planFrom is where the planner searches from, and restarts how often the
	// unit has been moved off it.
	planFrom mgl32.Vec3
	restarts int
	// asked is the goal as the caller gave it. planTicks is how many ticks the
	// current plan took to find, and walked how many it has been walked.
	asked     protocol.BlockPos
	planTicks int
	walked    int
	// from is the cell the current segment starts in, and jumps says whether
	// the planner needs a jump to cross it.
	from      protocol.BlockPos
	fromY     float32
	fromX     float32
	fromZ     float32
	jumps     bool
	jumpsFor  int
	segStart  mgl32.Vec2
	onWaypt   int
	replans   int
	lastDist  float64
	noGain    int
	planCount int
	held      int
	// misses counts the leaps of this walk that came down short.
	misses int
	// careful refuses a plan with a leap, or with a drop taller than a jump
	// takes the unit back up, either of which can leave it stuck.
	careful bool
	// dead, when set, answers a first plan already known to find no way.
	dead *deadWalks
}

func newNavigator(world path.Blocks, goal protocol.BlockPos, within float64) *navigator {
	// A goal hanging over a drop is reached on the floor below it, so arrival
	// is judged there rather than at a height the unit can never stand at.
	asked := goal
	if world != nil {
		goal, _ = path.Landing(world, goal)
	}
	return &navigator{world: world, goal: goal, asked: asked, within: within}
}

func (n *navigator) distance(p act.Pose) float64 {
	// The goal's floor may sit above its cell's bottom, as a slab's does.
	return float64(p.Feet.Sub(mgl32.Vec3{float32(n.goal.X()) + 0.5, float32(n.level(n.goal)), float32(n.goal.Z()) + 0.5}).Len())
}

// step drives the walk a tick. One that has ended is no longer held, however
// slow its plan was, or a caller that keeps it would never start another.
func (n *navigator) step(a Actuator) (Status, error) {
	st, err := n.advance(a)
	if st != Running {
		n.planner, n.planTicks = nil, 0
	}
	return st, err
}

func (n *navigator) advance(a Actuator) (Status, error) {
	p := a.Pose()
	if n.distance(p) <= n.within {
		return Done, nil
	}
	// The leap outlives the plan: replanning over a gap would plan from the
	// bottom of it.
	j := leapOf(a)
	if j.Under {
		j.Seen = a.Ticks()
	}
	if j.Fell {
		j.Fell = false
		// Each miss can hurt, so a walk gives up well before that adds up, and
		// so does a unit sent at the same gap by a new walk each time.
		n.misses++
		if worst := max(n.misses, j.Missed[j.To]); worst >= maxLeapMisses {
			delete(j.Missed, j.To)
			return Failed, fmt.Errorf("%w %d times", errMissedJump, worst)
		}
		n.plan = nil
	}
	if !p.OnGround && j.Under && (n.plan == nil || n.onWaypt >= n.patience()) && n.held < holdTicks {
		n.held++
		return n.tick(a, towardLeap(p, j))
	}
	if n.plan == nil || n.onWaypt >= n.patience() || (p.OnGround && n.straying(p)) {
		// A plan made from part way up a ladder starts at its foot, and
		// walking it from here would leave the ladder into a long fall. Let go
		// and slide down first.
		if col, ok := n.ladderNear(p); ok && !p.OnGround && n.held < holdTicks {
			n.held++
			return n.tick(a, slide(p, col))
		}
		ready, err := n.replan(p)
		if err != nil {
			return Failed, err
		}
		if !ready {
			return n.tick(a, act.Input{Yaw: p.Yaw, Pitch: p.Pitch})
		}
	}

	n.walked++
	wp := n.plan[n.idx]
	c := centre(wp)
	dx, dz := float64(c.X()-p.Feet.X()), float64(c.Z()-p.Feet.Z())
	dist := math.Hypot(dx, dz)
	last := n.idx == len(n.plan)-1

	reach := waypointReach
	if !last && leap(wp, n.plan[n.idx+1]) {
		reach = leapLineUp
	}
	// Mid-flight the unit is not yet on the ledge it is leaping to.
	if !last && dist <= reach && (p.OnGround || !leap(n.from, wp)) {
		if math.Abs(float64(p.Feet.Y())-n.level(wp)) > levelSlack {
			// A unit still above the waypoint has a drop to make, and walking
			// on is how it makes it; only one that came down short of the
			// waypoint's level has landed somewhere else than planned.
			if p.OnGround && float64(p.Feet.Y()) < n.level(wp) {
				// Landed on another level than planned.
				n.plan = nil
				return n.tick(a, act.Input{Yaw: p.Yaw})
			}
		} else {
			n.segStart = mgl32.Vec2{c.X(), c.Z()}
			n.from, n.fromY, n.fromX, n.fromZ = wp, float32(n.level(wp)), c.X(), c.Z()
			n.idx++
			n.onWaypt = 0
			wp = n.plan[n.idx]
			c = centre(wp)
			dx, dz = float64(c.X()-p.Feet.X()), float64(c.Z()-p.Feet.Z())
			dist = math.Hypot(dx, dz)
			last = n.idx == len(n.plan)-1
		}
	}

	if p.OnGround {
		n.held = 0
	}
	below := n.level(wp) < float64(p.Feet.Y())-levelSlack
	if col, ok := n.ladderNear(p); ok && below && !p.OnGround && col.X() == wp.X() && col.Z() == wp.Z() {
		n.onWaypt++
		return n.tick(a, slide(p, col))
	}

	in := act.Input{Forward: 1, Yaw: p.Yaw}
	if dist > 1e-3 {
		in.Yaw = float32(math.Atan2(-dx, dz) * 180 / math.Pi)
	}
	// Braking over a drop the unit has yet to step into would leave it perched
	// on the edge.
	// Nor short of it while still in a hazard or a cobweb, which leaves no
	// momentum to finish with.
	if last && dist < brakeDistance && !(below && p.OnGround) && !path.Caught(n.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z()) {
		in.Forward = 0
	}
	if leap(n.from, wp) {
		in.Jump = p.OnGround && dist <= leapReach && dist >= leapPast
		switch {
		case in.Jump:
			j.Under, j.To, j.FromY, j.Took, j.Seen = true, wp, p.Feet.Y(), a.Ticks(), a.Ticks()
		case !p.OnGround && !j.Under:
			j.Under, j.To, j.FromY, j.Took, j.Seen = true, wp, n.fromY, a.Ticks(), a.Ticks()
		}
	} else {
		in.Jump = p.OnGround && dist <= jumpReach && n.level(wp)-float64(p.Feet.Y()) > stepUp && n.needsJump(wp)
	}
	n.onWaypt++
	return n.tick(a, in)
}

// leap reports whether a move of a plan jumps over a cell.
func leap(from, to protocol.BlockPos) bool {
	dx, dz := to.X()-from.X(), to.Z()-from.Z()
	return dx*dx+dz*dz == 4 && (dx == 0 || dz == 0)
}

// patience is how many ticks a waypoint may take, longer for one at the far
// end of a ladder.
func (n *navigator) patience() int {
	rise := int(n.plan[n.idx].Y() - n.from.Y())
	return waitTicks + ladderTicksPerBlock*max(rise, -rise)
}

// ladderNear is a ladder cell the unit's body is in or just above.
func (n *navigator) ladderNear(p act.Pose) (protocol.BlockPos, bool) {
	at := cellOf(p.Feet)
	for _, off := range [...]mgl32.Vec3{{}, {0.3, 0, 0}, {-0.3, 0, 0}, {0, 0, 0.3}, {0, 0, -0.3}} {
		c := cellOf(p.Feet.Add(off))
		for y := at.Y(); y >= at.Y()-1; y-- {
			cell := protocol.BlockPos{c.X(), y, c.Z()}
			if name, known := n.world.Block(cell); known && name == "ladder" {
				return cell, true
			}
		}
	}
	return protocol.BlockPos{}, false
}

// slide is the input that lets a unit down a ladder: nothing once it is in the
// ladder's column, as walking into the wall there climbs instead.
func slide(p act.Pose, col protocol.BlockPos) act.Input {
	in := act.Input{Yaw: p.Yaw}
	if at := cellOf(p.Feet); at.X() != col.X() || at.Z() != col.Z() {
		c := centre(col)
		in.Forward = 1
		in.Yaw = float32(math.Atan2(-float64(c.X()-p.Feet.X()), float64(c.Z()-p.Feet.Z())) * 180 / math.Pi)
	}
	return in
}

// level is the height the unit's feet rest at in a waypoint's cell, which a
// slab or stair leaves between whole blocks.
func (n *navigator) level(wp protocol.BlockPos) float64 {
	if y, ok := path.Footing(n.world, wp); ok {
		return float64(y)
	}
	return float64(wp.Y())
}

// needsJump asks the planner whether the segment into wp takes a jump. A rise
// the unit can step, like a stair's, must not be jumped: the server counts the
// jump against its own prediction.
func (n *navigator) needsJump(wp protocol.BlockPos) bool {
	if n.jumpsFor != n.idx+1 {
		n.jumps, n.jumpsFor = path.NeedsJumpFrom(n.world, n.fromX, n.fromY, n.fromZ, wp), n.idx+1
	}
	return n.jumps
}

// tickError marks a failure to send an input, as opposed to a failure to plan.
// The first ends the skill; the second may only rule out one target.
type tickError struct{ err error }

func (e tickError) Error() string { return e.err.Error() }
func (e tickError) Unwrap() error { return e.err }

func (n *navigator) tick(a Actuator, in act.Input) (Status, error) {
	if err := a.Tick(in); err != nil {
		return Failed, tickError{err}
	}
	return Running, nil
}

// straying reports whether the unit is off the line it was planned along, as
// after a server correction.
func (n *navigator) straying(p act.Pose) bool {
	c := centre(n.plan[n.idx])
	a, b := n.segStart, mgl32.Vec2{c.X(), c.Z()}
	pt := mgl32.Vec2{p.Feet.X(), p.Feet.Z()}
	ab := b.Sub(a)
	t := float32(0)
	if l := ab.Dot(ab); l > 0 {
		t = pt.Sub(a).Dot(ab) / l
		t = float32(math.Max(0, math.Min(1, float64(t))))
	}
	return pt.Sub(a.Add(ab.Mul(t))).Len() > offCourse
}

// resume drops the plan, which the unit has left; the next step plans afresh
// and the lost-progress count starts over. The next replan also sets a new
// baseline, so the knockback that ended the fight is not counted as lost
// progress.
func (n *navigator) resume() {
	n.plan, n.planner, n.noGain, n.planCount = nil, nil, 0, 0
	n.restarts, n.planTicks = 0, 0
}

// holds says whether a walk should be left in place of one to goal. A plan can
// take several ticks, so a caller that starts a new walk as its target moves,
// or on a beat, could otherwise start them faster than any is found and never
// move. A walk planned within one tick is never held, and neither is one whose
// goal is now far off.
func (n *navigator) holds(goal protocol.BlockPos) bool {
	if n == nil || max(abs32(goal.X()-n.asked.X()), abs32(goal.Y()-n.asked.Y()), abs32(goal.Z()-n.asked.Z())) > planKeep {
		return false
	}
	if n.planner != nil {
		return true
	}
	// A slow plan is walked for long enough to be worth what it cost, and to
	// its end while its goal stands still.
	return n.planTicks > 1 && (goal == n.asked || n.walked < 2*n.planTicks)
}

// moved reports whether the unit is no longer where its plan is searched from.
// A fall is left to finish, since the search starts from where it ends.
func (n *navigator) moved(p act.Pose) bool {
	off := math.Hypot(float64(p.Feet.X()-n.planFrom.X()), float64(p.Feet.Z()-n.planFrom.Z()))
	return off > offCourse || p.OnGround && math.Abs(float64(p.Feet.Y()-n.planFrom.Y())) > offCourse
}

// replan plans from the unit's cell, a slice of the search each call, and says
// when the plan is ready. A replan that leaves the unit no nearer the goal than
// the last one counts against it, so a unit the server keeps pushing back gives
// up instead of walking forever.
func (n *navigator) replan(p act.Pose) (ready bool, err error) {
	// A plan from somewhere else would be walked from here in a straight line
	// to its first cell, over whatever lies between.
	restart := n.planner != nil && n.moved(p)
	if restart {
		n.planner = nil
		n.restarts++
	}
	if n.planner == nil {
		if !restart && n.planCount == 0 {
			if err := n.dead.lookup(cellOf(p.Feet), n.goal); err != nil {
				return false, err
			}
		}
		d := n.distance(p)
		// A search started again is the same replan, not another one.
		if !restart && n.planCount > 0 {
			n.replans++
			if d >= n.lastDist-gainEpsilon {
				n.noGain++
			} else {
				n.noGain = 0
			}
			if n.noGain >= maxNoGain {
				return false, fmt.Errorf("no progress after %d replans", maxNoGain)
			}
		}
		if !restart {
			n.lastDist = d
			n.planCount++
			n.planTicks = 0
		}
		// The plan being walked is what is wrong, so it is not walked meanwhile.
		n.plan = nil
		n.planFrom = mgl32.Vec3{p.Feet.X(), path.Settle(n.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z()), p.Feet.Z()}
		n.planner = path.NewPlanner(n.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z(), n.goal, 0)
	}

	slice := planSlice
	// Waiting in a hazard or a cobweb costs more than a late tick.
	if n.restarts > maxPlanRestarts || path.Caught(n.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z()) {
		slice = math.MaxInt
	}
	n.planTicks++
	if n.dead != nil {
		n.dead.planned = true
	}
	plan, over, err := n.planner.Step(slice)
	if !over {
		return false, nil
	}
	n.planner, n.restarts, n.walked = nil, 0, 0
	// With no way on, the unit still walks out; the next plan, made from safety,
	// says there is none.
	if err != nil && !errors.Is(err, path.ErrOnlyOut) {
		err = fmt.Errorf("walking to the goal: %w%s", err, n.where(p))
		if n.planCount == 1 {
			n.dead.remember(cellOf(n.planFrom), n.goal, err)
		}
		return false, err
	}
	if len(plan) == 0 {
		plan = []protocol.BlockPos{n.goal}
	}
	if n.careful && risky(n.world, cellOf(n.planFrom.Add(mgl32.Vec3{0, 0.01, 0})), n.planFrom.Y(), plan) {
		return false, errRiskyWay
	}
	n.plan, n.idx, n.onWaypt = plan, 0, 0
	// An airborne unit is judged from where it lands, as the plan was, or the
	// first jump would be measured from mid-air.
	feet := p.Feet
	if !p.OnGround {
		feet[1] = path.Settle(n.world, feet.X(), feet.Y(), feet.Z())
	}
	n.from, n.fromY, n.fromX, n.fromZ, n.jumpsFor = cellOf(feet), feet.Y(), feet.X(), feet.Z(), 0
	n.segStart = mgl32.Vec2{p.Feet.X(), p.Feet.Z()}
	return true, nil
}

// risky says a plan leaps a gap or drops further than the unit can jump back
// up. It starts in cell from with the feet at y, and heights are those the
// feet rest at, which a slab or a stair puts part way up a cell.
func risky(world path.Blocks, from protocol.BlockPos, y float32, plan []protocol.BlockPos) bool {
	for _, to := range plan {
		at, ok := path.Footing(world, to)
		if !ok {
			at = float32(to.Y())
		}
		if leap(from, to) || !path.CanJumpBack(y-at) {
			return true
		}
		from, y = to, at
	}
	return false
}

// where says in general terms what keeps a unit with no path where it is, as a
// failure never says where that is.
func (n *navigator) where(p act.Pose) string {
	switch {
	case !path.ShutIn(n.world, p.Feet.X(), p.Feet.Y(), p.Feet.Z()):
		return ""
	case n.level(n.goal) > float64(p.Feet.Y())+1:
		return " (in a hole)"
	}
	return " (shut in)"
}

// Navigate walks to within a distance of a goal cell.
type Navigate struct {
	self func() belief.Snapshot
	nav  *navigator
	// dimension is the one the goal is in, held from AnchorTo or Ready: a
	// reflex's walk has neither and is replaced as the fight moves.
	dimension int32
	anchored  bool
}

// NewNavigate is done when the feet are within the given distance of the goal
// cell's floor centre.
func NewNavigate(world path.Blocks, self func() belief.Snapshot, goal protocol.BlockPos, within float64) Skill {
	return &Navigate{self: self, nav: newNavigator(world, goal, within)}
}

func (n *Navigate) Name() string { return "navigate" }

// AnchorTo says which dimension the goal is in, for a walk that may wait
// before it starts. Without it the walk takes the one it starts in.
func AnchorTo(s Skill, dimension int32) {
	if n, ok := s.(*Navigate); ok {
		n.dimension, n.anchored = dimension, true
	}
}

// Holds reports whether a walk should be kept rather than replaced by one to
// goal.
func Holds(s Skill, goal protocol.BlockPos) bool {
	n, ok := s.(*Navigate)
	return ok && n.nav.holds(goal)
}

// Resume plans again from wherever the unit now stands.
func (n *Navigate) Resume() { n.nav.resume() }

func (n *Navigate) Ready(s belief.Snapshot) error {
	if err := n.check(s); err != nil {
		return err
	}
	AnchorTo(n, s.Dimension)
	return nil
}

func (n *Navigate) check(s belief.Snapshot) error {
	if n.anchored && s.Dimension != n.dimension {
		return errDimensionChanged
	}
	return walkable(s)
}

func (n *Navigate) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	if err := n.check(n.self()); err != nil {
		return Failed, err
	}
	return n.nav.step(a)
}
