package life

import (
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// The perch log only watches: nothing the unit does reads it.

const (
	// perchNudge is how far a counted perch may drift from where it began and
	// still be that perch.
	perchNudge = 0.5
	// perchMerge is how long, in ticks, the dragon may move or drop out of
	// sight and settle back on the same spot without that being a new perch.
	perchMerge = 40
	// perchSame is how near that spot it must settle.
	perchSame = 1.0
	// portalRadius and portalHeight bound a perch on the exit portal, which
	// stands at the End's origin: across from it, and above the highest
	// bedrock there.
	portalRadius = 6.0
	portalHeight = 10.0
	// portalScan is the column searched for that bedrock.
	portalScan = 120
	// perchKept is how many perches the status API carries.
	perchKept = 64
)

// Why a perch ended.
const (
	perchMoved  = "moved"
	perchGone   = "gone"
	perchClosed = "closed"
)

// Perch is one dragon perch as a warrior saw it, in the form /v1/state serves.
// From and To are unix milliseconds, so that warriors' perches can be matched.
type Perch struct {
	N    uint64 `json:"n"`
	From int64  `json:"from"`
	To   int64  `json:"to"`
	// Portal says the dragon sat on the exit portal, where it can be reached;
	// otherwise it only hung still somewhere.
	Portal  bool `json:"portal"`
	Reached bool `json:"reached"`
	Hit     bool `json:"hit"`
}

// perchStay is what the warrior did while the dragon stayed still.
type perchStay struct {
	reached   bool
	reachedAt uint64
	breath    uint64
}

type perchOpen struct {
	n            uint64
	from         uint64
	fromTime     int64
	pos          mgl32.Vec3
	height       float64
	heightKnown  bool
	portal       bool
	stay         perchStay
	swings, hits uint64
	// brokeAt is the tick the dragon moved or vanished, zero while it sits,
	// and why and brokeTime what to report if it does not come back.
	brokeAt   uint64
	brokeTime int64
	why       string
}

type perchLog struct {
	// dragon is the runtime id being watched, stillAt where it last settled
	// and stillSince when; before is the stay not yet counted as a perch.
	dragon     uint64
	stillAt    mgl32.Vec3
	stillSince uint64
	stillTime  int64
	before     perchStay
	cur        *perchOpen
}

// perchTick is called once a tick for a warrior. It follows the dragon itself,
// not the fight's target, so turning to an enderman does not split a perch.
func (l *Life) perchTick(p act.Pose) {
	l.mu.Lock()
	dead := l.dead
	l.mu.Unlock()
	if dead {
		return
	}
	var d belief.Entity
	l.ents.Each(func(e belief.Entity) {
		if name(e.Type) == "ender_dragon" && (d.ID == 0 || e.ID < d.ID) {
			d = e
		}
	})
	r := &l.perch
	now := time.Now().UnixMilli()
	sitting := r.cur != nil && r.cur.brokeAt == 0
	tolerance := float32(perchEpsilon)
	if sitting {
		tolerance = perchNudge
	}
	if d.ID == 0 || d.ID != r.dragon || d.Pos.Sub(r.stillAt).Len() > tolerance {
		if sitting {
			r.cur.brokeAt, r.cur.brokeTime, r.cur.why = l.tick, now, perchMoved
			if d.ID == 0 {
				r.cur.why = perchGone
			}
		}
		r.dragon, r.stillAt, r.stillSince, r.stillTime = d.ID, d.Pos, l.tick, now
		r.before = perchStay{}
	}
	if c := r.cur; c != nil && c.brokeAt != 0 && l.tick-c.brokeAt > perchMerge+perchStill {
		l.perchFinish()
	}
	if d.ID == 0 {
		return
	}

	stay := &r.before
	if c := r.cur; c != nil && c.brokeAt == 0 {
		stay = &c.stay
	}
	if !stay.reached && eyeToOrigin(p, d) <= perchStrike {
		stay.reached, stay.reachedAt = true, l.tick
	}
	if inBreath(l.breath(), p.Feet) {
		stay.breath++
	}

	if l.tick-r.stillSince >= perchStill {
		if c := r.cur; c != nil && c.brokeAt != 0 {
			if r.stillSince-c.brokeAt <= perchMerge && d.Pos.Sub(c.pos).Len() <= perchSame {
				c.brokeAt = 0
				c.stay.breath += r.before.breath
				if !c.stay.reached && r.before.reached {
					c.stay.reached, c.stay.reachedAt = true, r.before.reachedAt
				}
			} else {
				l.perchFinish()
			}
		}
		if r.cur == nil {
			l.perchStart(d)
		}
	}
	l.perchRecord(now)
}

func (l *Life) perchStart(d belief.Entity) {
	r := &l.perch
	c := &perchOpen{from: r.stillSince, fromTime: r.stillTime, pos: d.Pos, stay: r.before}
	c.portal = horizontal(d.Pos, mgl32.Vec3{0.5, 0, 0.5}) <= portalRadius
	if top, ok := l.portalTop(); ok {
		c.height, c.heightKnown = float64(d.Pos.Y())-float64(top), true
		c.portal = c.portal && c.height <= portalHeight
	}
	t := &l.tel
	t.mu.Lock()
	t.perchSeq++
	c.n = t.perchSeq
	for _, s := range []*FightStats{&t.total, &t.fight} {
		if c.portal {
			s.PerchesSeen++
		} else {
			s.PerchesElsewhere++
		}
	}
	if len(t.perches) >= perchKept {
		t.perches = append(t.perches[:0], t.perches[1:]...)
	}
	t.perches = append(t.perches, Perch{N: c.n, From: c.fromTime, To: c.fromTime, Portal: c.portal})
	t.mu.Unlock()
	r.cur = c
}

// portalTop is the highest bedrock in the column at the End's origin.
func (l *Life) portalTop() (int32, bool) {
	for y := int32(portalScan); y >= 0; y-- {
		if n, ok := l.world.Block(protocol.BlockPos{0, y, 0}); ok && name(n) == "bedrock" {
			return y, true
		}
	}
	return 0, false
}

// perchRecord brings the served record up to date as the perch goes, so that
// one still open when a fight ends is already counted.
func (l *Life) perchRecord(now int64) {
	c := l.perch.cur
	if c == nil {
		return
	}
	if c.brokeAt != 0 {
		now = c.brokeTime
	}
	t := &l.tel
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.perches {
		e := &t.perches[i]
		if e.N != c.n {
			continue
		}
		e.To = now
		reached, hit := c.stay.reached && !e.Reached, c.hits > 0 && !e.Hit
		e.Reached, e.Hit = c.stay.reached, c.hits > 0
		if !e.Portal {
			return
		}
		for _, s := range []*FightStats{&t.total, &t.fight} {
			if reached {
				s.PerchesReached++
			}
			if hit {
				s.PerchesHit++
			}
		}
		return
	}
}

// perchSwing and perchHit count the unit's blows at the dragon during a perch.
// A hit may be answered just after the dragon has left.
func (l *Life) perchSwing(target uint64) {
	if c := l.perch.cur; c != nil && c.brokeAt == 0 && target == l.perch.dragon {
		c.swings++
	}
}

func (l *Life) perchHit(typ string) {
	if c := l.perch.cur; c != nil && typ == "ender_dragon" {
		c.hits++
		l.perchRecord(time.Now().UnixMilli())
	}
}

// perchFinish logs the perch under way, if there is one.
func (l *Life) perchFinish() {
	c := l.perch.cur
	if c == nil {
		return
	}
	end, why := l.tick, perchClosed
	if c.brokeAt != 0 {
		end, why = c.brokeAt, c.why
	}
	l.perchRecord(time.Now().UnixMilli())
	l.perch.cur = nil
	seconds := func(ticks uint64) float64 { return round2(float64(ticks) / 20) }
	// The dragon lives only in the End, whose portal is its origin, so these
	// offsets say nothing of the overworld.
	f := map[string]any{
		"start":          float64(c.fromTime) / 1000,
		"seconds":        seconds(end - c.from),
		"breath_seconds": seconds(c.stay.breath),
		"swings":         c.swings,
		"hits":           c.hits,
		"dx":             round2(float64(c.pos.X())),
		"dz":             round2(float64(c.pos.Z())),
		"portal":         c.portal,
		"ended":          why,
	}
	if c.heightKnown {
		f["height"] = round2(c.height)
	}
	if c.stay.reached {
		f["reach_seconds"] = seconds(c.stay.reachedAt - c.from)
	}
	l.logEvent("perch", f)
}
