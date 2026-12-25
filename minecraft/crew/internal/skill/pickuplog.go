package skill

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// How far from a broken block an item is still taken to be a drop worth
// reporting: further than a drop is thrown, so one that strayed still shows.
const dropReportRadius = 6

// WithDrops lets a skill say which item entities lay near a drop it missed.
func WithDrops(d DropSource) Option { return func(o *options) { o.drops = d } }

// Reporting has a Mine log each missed drop to the logger of the options, with
// the items their drop source knew of. One digging with a pickaxe also steps
// towards the drop that source shows for its break.
func Reporting(opts ...Option) MineOption {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return func(m *Mine) { m.log, m.drops = o.log, o.drops }
}

// dropWatch is what was seen of the items near one break.
type dropWatch struct {
	// before holds the items that already lay there when the break started.
	before map[uint64]bool
	// appeared holds each later item as last seen, so one that is gone again
	// by the time of the miss is still reported.
	appeared []belief.Dropped
	// lying holds those of them the last look still found.
	lying map[uint64]dropSight
}

type dropSight struct {
	first mgl32.Vec3
	at    mgl32.Vec3
	// Looks in a row that found the item where it was.
	still int
}

func (m *Mine) nearDrops() []belief.Dropped {
	return m.drops.DroppedNear(centre(m.target), dropReportRadius)
}

// startWatch notes what lies near the target before its break begins.
func (m *Mine) startWatch() {
	if m.drops == nil {
		return
	}
	m.watch = dropWatch{before: map[uint64]bool{}}
	for _, d := range m.nearDrops() {
		m.watch.before[d.ID] = true
	}
}

func (m *Mine) watchDrops() {
	if m.drops == nil {
		return
	}
	lying := map[uint64]dropSight{}
next:
	for _, d := range m.nearDrops() {
		if m.watch.before[d.ID] {
			continue
		}
		s, seen := m.watch.lying[d.ID]
		switch {
		case !seen:
			s = dropSight{first: d.Pos, at: d.Pos}
		case s.at == d.Pos:
			s.still++
		default:
			s.at, s.still = d.Pos, 0
		}
		lying[d.ID] = s
		for i := range m.watch.appeared {
			if m.watch.appeared[i].ID == d.ID {
				m.watch.appeared[i] = d
				continue next
			}
		}
		m.watch.appeared = append(m.watch.appeared, d)
	}
	m.watch.lying = lying
}

// seenDrop is where this break's drop lies, if the unit may go by that: an
// item that was not there before the break, first seen by the broken block, of
// the wanted kind if that is known, and at rest on the unit's floor. Only
// digging with a pickaxe goes by it; felling walks to its drops itself, and
// leaves shed more kinds of item than the one wanted.
func (m *Mine) seenDrop(feet mgl32.Vec3) (mgl32.Vec3, bool) {
	// With nothing noted before a break, any old item would pass as new.
	if m.tool != "pickaxe" || m.watch.before == nil {
		return mgl32.Vec3{}, false
	}
	from := centre(m.target)
	kind, known := m.wantedKind()
	for _, d := range m.watch.appeared {
		s, lying := m.watch.lying[d.ID]
		if lying && s.still >= restLooks && (!known || d.Item == kind) &&
			axisGap(from, s.first) <= dropSpawn && math.Abs(float64(s.at.Y()-feet.Y())) <= dropLevel {
			return s.at, true
		}
	}
	return mgl32.Vec3{}, false
}

// wantedKind is the network id of the wanted item, which only a stack of it
// already held tells.
func (m *Mine) wantedKind() (int32, bool) {
	for _, it := range m.self().Inventory {
		if it.Name == m.item && it.Wire != nil {
			return it.Wire.NetworkID, true
		}
	}
	return 0, false
}

// logMiss reports a break that brought nothing. A chancy block brings nothing
// most of the time, so its misses are not reported.
func (m *Mine) logMiss(p act.Pose) {
	if m.log == nil || m.missLimit > maxMisses {
		return
	}
	fields := map[string]any{
		"block": m.block, "target": m.target, "feet": p.Feet, "rest": m.dropRest(),
		"miss": m.misses, "waited_ticks": m.waited,
		// False when the block went before this unit began on it, so no
		// drop here can be called new.
		"started": m.breakStarted, "free_slots": inventorySlots - len(m.self().Inventory),
	}
	if m.drops != nil {
		var items []map[string]any
		lying := map[uint64]bool{}
		add := func(d belief.Dropped, gone bool) {
			item := map[string]any{"id": d.ID, "item": d.Item, "count": d.Count, "pos": d.Pos, "gone": gone}
			if m.watch.before != nil {
				item["new"] = !m.watch.before[d.ID]
			}
			items = append(items, item)
		}
		for _, d := range m.nearDrops() {
			lying[d.ID] = true
			add(d, false)
		}
		for _, d := range m.watch.appeared {
			if !lying[d.ID] {
				add(d, true)
			}
		}
		fields["drops"] = items
	}
	m.log.Info("pickup_missed", fields)
}
