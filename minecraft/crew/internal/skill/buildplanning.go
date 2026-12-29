package skill

import (
	"errors"
	"math"
	"slices"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// givesPerTick bounds the cells a build sets aside between two inputs. Each
	// costs a look round for somewhere to stand, and a dead walk answers at
	// once, so without it a roof's worth of cells would be tried in one tick.
	givesPerTick = 4
	// slowPlanning is how much planning without a block placed or broken is
	// worth a line in the log.
	slowPlanning = 5 * time.Second
	// freshLooks is how often a cell is tried with every walk searched before
	// it fails a build that memory had a say in.
	freshLooks = 2
)

// deadWalks remembers the walks from one cell that found no way, so that the
// many cells of a roof sharing a spot to stand on cost one search and not one
// each. A search is only the same while nothing has been built or broken, so
// whoever changes the world forgets them.
type deadWalks struct {
	from protocol.BlockPos
	errs map[protocol.BlockPos]error
	// planned is set whenever a walk was planned or answered from memory.
	planned bool
	// recalled is set once a walk has been answered from memory since the last
	// time it was emptied.
	recalled bool
}

func (d *deadWalks) lookup(from, to protocol.BlockPos) error {
	if d == nil {
		return nil
	}
	d.planned = true
	if from != d.from {
		return nil
	}
	err := d.errs[to]
	if err != nil {
		d.recalled = true
	}
	return err
}

func (d *deadWalks) remember(from, to protocol.BlockPos, err error) {
	if d == nil {
		return
	}
	if from != d.from || d.errs == nil {
		d.from, d.errs = from, map[protocol.BlockPos]error{}
	}
	d.errs[to] = err
}

// movedTo empties the memory of walks from any other cell: by the time the unit
// is back, others may have been about. That memory had a say is still so.
func (d *deadWalks) movedTo(at protocol.BlockPos) {
	if at != d.from {
		d.errs = nil
	}
}

func (d *deadWalks) forget() {
	if d != nil {
		d.errs, d.recalled = nil, false
	}
}

// pillarSearch looks for the first pillar that can be walked to, a slice of a
// path search each tick: tried all at once, the searches that fail hold the
// unit's tick loop for many seconds on a small CPU.
type pillarSearch struct {
	// why is the failure the pillar is meant to cure.
	why     error
	pending []int
	// groups are the choices, those placed from the pillar's top ahead of
	// those that need a walk from it.
	groups [2][]pillarChoice
	group  int
	next   int
	// origin is the cell the candidates are being judged from, once started.
	origin  protocol.BlockPos
	started bool
	planner *path.Planner
	trying  pillarChoice
	// restarts is how often the unit has been moved off a search.
	restarts int
	// searched and levels hold one group's spending of pillarPaths and
	// levelPaths, and caught its choice to get out of a hazard by.
	searched map[protocol.BlockPos]bool
	levels   map[int32]int
	caught   *pillarChoice
	// out is the first caught choice of any group.
	out *pillarChoice
}

func newPillarSearch(direct, walked []pillarChoice) *pillarSearch {
	s := &pillarSearch{groups: [2][]pillarChoice{direct, walked}}
	for _, found := range s.groups {
		sortPillars(found)
	}
	s.clear()
	return s
}

func (s *pillarSearch) clear() {
	s.next, s.searched, s.levels, s.caught = 0, map[protocol.BlockPos]bool{}, map[int32]int{}, nil
}

// step spends up to one planSlice, or finishes the search at once where the
// navigator would plan at once: for a unit in a hazard or a cobweb, and for one
// moved too often for slices ever to add up. over says ok and best are final.
func (s *pillarSearch) step(world path.Blocks, pose act.Pose, dead *deadWalks) (best pillarChoice, ok, over bool) {
	if at := cellOf(pose.Feet); !s.started {
		s.origin, s.started = at, true
	} else if at != s.origin {
		// Moved off where the search started: what it found is for elsewhere.
		s.origin = at
		s.group, s.planner, s.out = 0, nil, nil
		s.clear()
		s.restarts++
	}
	slice := planSlice
	if s.restarts > maxPlanRestarts || path.Caught(world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z()) {
		slice = math.MaxInt
	}
	for s.group < len(s.groups) {
		found := s.groups[s.group]
		if s.planner == nil {
			if s.next == len(found) || len(s.searched) == pillarPaths {
				if s.out == nil {
					s.out = s.caught
				}
				s.group++
				s.clear()
				continue
			}
			c := found[s.next]
			s.next++
			if s.searched[c.base] || s.levels[c.base.Y()] == levelPaths {
				continue
			}
			s.searched[c.base] = true
			s.levels[c.base.Y()]++
			if dead.lookup(cellOf(pose.Feet), c.base) != nil {
				continue
			}
			s.trying = c
			s.planner = path.NewPlanner(world, pose.Feet.X(), pose.Feet.Y(), pose.Feet.Z(), c.base, 0)
		}
		_, done, err := s.planner.Step(slice)
		if !done {
			return pillarChoice{}, false, false
		}
		s.planner = nil
		switch {
		case err == nil:
			return s.trying, true, true
		case errors.Is(err, path.ErrOnlyOut):
			if s.caught == nil {
				c := s.trying
				s.caught = &c
			}
		default:
			dead.remember(s.origin, s.trying.base, err)
		}
		// One search that fails is a slice's worth and more.
		if slice == planSlice {
			return pillarChoice{}, false, false
		}
	}
	// Walking to a pillar is what takes a unit out of a hazard with no way to
	// any.
	if s.out != nil {
		return *s.out, true, true
	}
	return pillarChoice{}, false, true
}

func sortPillars(found []pillarChoice) {
	slices.SortStableFunc(found, comparePillars)
}

// built is a number that changes whenever the stamp adds a block or takes one
// away, or finishes a pillar.
func (b *Build) built() int { return b.Progress() + b.rep.Cleared + b.rep.Pillars }

// planTime is the planning done since the stamp last changed the world.
type planTime struct {
	built  int
	spent  time.Duration
	last   time.Time
	logged bool
}

// noteBuilt starts over what only held while the stamp stayed as it was.
func (b *Build) noteBuilt() {
	if built := b.built(); built != b.planning.built {
		b.planning = planTime{built: built}
		b.dead.forget()
	}
}

// timePlanning logs, once per stretch, planning that has gone on long enough to
// look like a unit that has stopped. A step that planned counts in full, and so
// does the wait for it when the one before planned too: on a small CPU most of
// the time passes between steps.
func (b *Build) timePlanning(began time.Time, planned bool) {
	b.noteBuilt()
	p := &b.planning
	if !planned {
		p.last = time.Time{}
		return
	}
	now := b.now()
	if p.last.IsZero() {
		p.last = began
	}
	p.spent, p.last = p.spent+now.Sub(p.last), now
	if p.spent < slowPlanning || p.logged || b.log == nil {
		return
	}
	p.logged = true
	b.log.Info("blueprint_planning_slow", map[string]any{
		"blueprint": b.spec.Name, "progress": b.Progress(), "total": b.rep.Total,
		"seconds": int(p.spent.Seconds()),
	})
}
