package skill

import (
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// How far from a broken block an item is still taken to be a drop worth
// reporting: further than a drop is thrown, so one that strayed still shows.
const dropReportRadius = 6

// WithDrops lets a skill say which item entities lay near a drop it missed.
func WithDrops(d DropSource) Option { return func(o *options) { o.drops = d } }

// Reporting has a Mine log each missed drop to the logger of the options, with
// the items their drop source knew of.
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
next:
	for _, d := range m.nearDrops() {
		if m.watch.before[d.ID] {
			continue
		}
		for i := range m.watch.appeared {
			if m.watch.appeared[i].ID == d.ID {
				m.watch.appeared[i] = d
				continue next
			}
		}
		m.watch.appeared = append(m.watch.appeared, d)
	}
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
