package insight

import (
	"maps"
	"slices"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/unitlog"
)

// RuleReconnects is R8.
const RuleReconnects = "R8"

type drop struct {
	id int64
	at time.Time
	// session is a lost world session, as against a status poll that failed.
	session bool
}

// outages merges a unit's drops, oldest first, so that one outage seen both
// ways is one drop: its session times out some while after the polls fail. A
// drop stands for at most one of the other kind, so a second one is its own.
func outages(ds []drop, same time.Duration) []drop {
	var out []drop
	var paired []bool
	for _, d := range ds {
		i := 0
		for ; i < len(out); i++ {
			if !paired[i] && out[i].session != d.session && d.at.Sub(out[i].at) <= same {
				break
			}
		}
		if i < len(out) {
			paired[i] = true
			continue
		}
		out, paired = append(out, d), append(paired, false)
	}
	return out
}

// Reconnects is R8: a unit that went offline to crew-control, or lost a session
// that had reached its world, cfg.ReconnectDrops times within
// cfg.ReconnectWindow, held until it has stayed on for cfg.ReconnectQuiet. A
// drop that cfg.CommonShare of its world had together is the server's or a
// rollout's, and one from before a stop is finished business; neither counts.
// stopped is when each unit was last seen declared stopped, now if it still is.
func Reconnects(cfg Config, now time.Time, units map[string][]unitlog.Event, worlds map[string]string, stopped map[string]time.Time) []Finding {
	world := map[string]string{}
	drops := map[string][]drop{}
	for u, es := range units {
		for _, e := range es {
			if e.At.After(now) {
				continue
			}
			if e.World != "" {
				world[u] = e.World
			}
			if e.Kind == unitlog.KindOffline || e.LostSession {
				drops[u] = append(drops[u], drop{e.ID, e.At, e.LostSession})
			}
		}
	}
	maps.Copy(world, worlds)
	size := map[string]int{}
	for u, w := range world {
		if at, ok := stopped[u]; !ok || at.Before(now) {
			size[w]++
		}
	}
	shared := func(w string, at time.Time) bool {
		n := 0
		for u, ds := range drops {
			if world[u] == w && slices.ContainsFunc(ds, func(d drop) bool { return d.at.Sub(at).Abs() <= cfg.SharedWithin }) {
				n++
			}
		}
		return n >= cfg.CommonUnits && float64(n) >= cfg.CommonShare*float64(size[w])
	}

	var out []Finding
	for _, u := range slices.Sorted(maps.Keys(drops)) {
		var own []drop
		for _, d := range outages(drops[u], cfg.SameOutage) {
			if at, ok := stopped[u]; (!ok || d.at.After(at)) && !shared(world[u], d.at) {
				own = append(own, d)
			}
		}
		firing := false
		for i, d := range own {
			if i > 0 && d.at.Sub(own[i-1].at) >= cfg.ReconnectQuiet {
				firing = false
			}
			if i+1 >= cfg.ReconnectDrops && d.at.Sub(own[i+1-cfg.ReconnectDrops].at) <= cfg.ReconnectWindow {
				firing = true
			}
		}
		if !firing || now.Sub(own[len(own)-1].at) >= cfg.ReconnectQuiet {
			continue
		}
		var ev []int64
		for _, d := range own[max(0, len(own)-cfg.ReconnectDrops):] {
			ev = append(ev, d.id)
		}
		out = append(out, Finding{Rule: RuleReconnects, Unit: u, Severity: SevWarn, Evidence: ev,
			Detail: "keeps losing its status link or its server session"})
	}
	return out
}
