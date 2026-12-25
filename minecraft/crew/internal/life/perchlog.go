package life

import (
	"github.com/go-gl/mathgl/mgl32"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// perchLog counts one dragon perch for this warrior. It only watches: nothing
// the unit does reads it. It follows the dragon itself, not the fight's
// target, so turning to an enderman mid-perch does not split one perch in two.
type perchLog struct {
	dragon     uint64
	stillAt    mgl32.Vec3
	stillSince uint64

	// open says a perch is being counted, from the tick the dragon stopped.
	open      bool
	from      uint64
	reached   bool
	reachedAt uint64
	breath    uint64
	swings0   uint64
	hits      uint64
}

// perchTick is called once a tick for a warrior.
func (l *Life) perchTick(p act.Pose) {
	var d belief.Entity
	l.ents.Each(func(e belief.Entity) {
		if name(e.Type) == "ender_dragon" && (d.ID == 0 || e.ID < d.ID) {
			d = e
		}
	})
	r := &l.perch
	if d.ID == 0 {
		l.perchEnd()
		r.dragon = 0
		return
	}
	if d.ID != r.dragon || d.Pos.Sub(r.stillAt).Len() > perchEpsilon {
		l.perchEnd()
		r.dragon, r.stillAt, r.stillSince = d.ID, d.Pos, l.tick
		return
	}
	if l.tick-r.stillSince < perchStill {
		return
	}
	if !r.open {
		r.open, r.from = true, r.stillSince
		r.reached, r.breath, r.hits = false, 0, 0
		l.tel.mu.Lock()
		r.swings0 = l.tel.total.Swings
		l.tel.mu.Unlock()
	}
	if !r.reached && eyeToOrigin(p, d) <= perchStrike {
		r.reached, r.reachedAt = true, l.tick
	}
	if inBreath(l.breath(), p.Feet) {
		r.breath++
	}
}

// perchEnd logs and counts the perch under way, if there is one.
func (l *Life) perchEnd() {
	r := &l.perch
	if !r.open {
		return
	}
	r.open = false
	seconds := func(ticks uint64) float64 { return round2(float64(ticks) / 20) }
	t := &l.tel
	t.mu.Lock()
	swings := t.total.Swings - r.swings0
	for _, s := range []*FightStats{&t.total, &t.fight} {
		s.PerchesSeen++
		if r.reached {
			s.PerchesReached++
		}
		if r.hits > 0 {
			s.PerchesHit++
		}
	}
	t.mu.Unlock()
	f := map[string]any{
		"seconds":        seconds(l.tick - r.from),
		"breath_seconds": seconds(r.breath),
		"swings":         swings,
		"hits":           r.hits,
	}
	if r.reached {
		f["reach_seconds"] = seconds(r.reachedAt - r.from)
	}
	l.logEvent("perch", f)
}
