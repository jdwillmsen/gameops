package arena

import (
	"errors"
	"fmt"
	"time"
)

// The pit is a second 3 x 3 hole in the floor, opened between waves to take
// the mobs a wave left behind. It uses the lift's lock, saves, check and
// restore.
//
// It stands south of the centre, where the royal box looks down on it: far
// from the lift, well inside the light ring and nowhere near a gate or the
// north side where the squad forms up. Rallies are measured from wherever a
// warrior stands, so no place is out of their way; the fence is what keeps a
// unit out.
const (
	pitDistance = 20

	pitWarnings = 3
	pitOpenFor  = 5
	pitBeat     = time.Second
)

// hole is one 3 x 3 opening, by how far south of the arena's centre it is.
type hole struct{ dz int }

var (
	liftHole = hole{}
	pitHole  = hole{dz: pitDistance}
)

// PitMode says when the pit opens between waves.
type PitMode int

const (
	PitOff PitMode = iota
	// PitLeftovers opens it only when the wave left mobs behind.
	PitLeftovers
	PitAlways
)

// PitCentre is the floor block in the middle of the pit.
func PitCentre(origin Point) Point {
	origin.Z += pitDistance
	return origin
}

// Pit warns, opens, holds open a moment and puts the floor back. With
// Leftovers it also drops the waves' surviving mobs in and clears them. Nobody
// has to be there for it.
func (e *Entrance) Pit() (err error) {
	if e.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	e.fresh()
	if err := e.acquire(); err != nil {
		return err
	}
	defer func() {
		if rerr := e.restore(); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	if err := e.prepare(partPit); err != nil {
		return err
	}
	if err := e.openPit(); err != nil {
		return fmt.Errorf("arena: pit: %w", err)
	}
	return nil
}

func (e *Entrance) openPit() error {
	h := pitHole
	rim := e.at(0, 1, h.dz)
	for i := range pitWarnings {
		if err := e.step(pitBeat,
			"title "+e.effectsAt()+" actionbar The floor is opening, stand clear",
			fmt.Sprintf("playsound note.bass %s %s 4 %.1f", e.effectsAt(), rim, 0.6+0.3*float64(i)),
			"particle minecraft:campfire_smoke_particle "+rim,
			"particle minecraft:knockback_roar_particle "+rim,
		); err != nil {
			return err
		}
	}
	outside := e.outside(h)
	if err := e.clear(h, outside); err != nil {
		return err
	}
	const r = liftReach
	bars := func(x0, z0, x1, z1 int) string {
		return e.fill(x0, 1, h.dz+z0, x1, 2, h.dz+z1, "iron_bars")
	}
	// Nothing can jump two blocks, so the fence keeps every walker out. The
	// ladder climbs the inside of the post, which is the way out for anyone
	// who gets in with no director left to lift them.
	err := e.step(pitBeat,
		"tp "+e.volume(h, "a[")+" "+outside,
		bars(-r, -r, r, -r),
		bars(-r, r, r, r),
		bars(-r, 1-r, -r, -1),
		bars(-r, 1, -r, r-1),
		bars(r, 1-r, r, r-1),
		e.fill(-r, 1, h.dz, -r, 2, h.dz, "cut_sandstone"),
		e.fill(-1, -2, h.dz-1, 1, 0, h.dz+1, "air"),
		e.fill(-1, -2, h.dz, -1, 2, h.dz, `ladder ["facing_direction"=5]`),
		"playsound tile.piston.in "+e.effectsAt()+" "+rim+" 4 0.6",
	)
	if err != nil {
		return err
	}
	if err := e.owned(); err != nil {
		return err
	}
	lift := "tp " + e.shaft(h, "a[") + " " + outside
	cmds := []string{lift}
	if e.Leftovers {
		cmds = append(cmds, "tp @e[tag="+waveTag+",type=!player] "+e.onPlatform(h, 1))
	}
	for range pitOpenFor {
		if err := e.step(pitBeat, cmds...); err != nil {
			return err
		}
		cmds = []string{lift}
	}
	if !e.Leftovers {
		return nil
	}
	// Not only what is still down there: a mob can climb the ladder out.
	_, err = e.send(e.guard("kill @e[tag=" + waveTag + ",type=!player]"))
	return err
}

// pitBetweenWaves opens the pit if this run wants one now.
func (d *Director) pitBetweenWaves() error {
	switch d.Pit {
	case PitOff:
		return nil
	case PitLeftovers:
		n, err := d.countMobs(countCommand(), "wave")
		if stop := d.interrupted(); stop != nil {
			return stop
		}
		// A count that cannot be read costs the pit, not the fight.
		if err != nil {
			d.logf("arena: no pit: %v", err)
			return nil
		}
		if n == 0 {
			return nil
		}
	}
	return d.openPit()
}

// openPit runs the pit between waves. One that fails is reported and the fight
// goes on.
func (d *Director) openPit() error {
	e := &Entrance{
		Console: d.Console, Origin: d.Layout.Origin(), Leftovers: true,
		Out: d.Out, Now: d.Now, Sleep: d.Sleep, Context: d.Interrupt,
	}
	if err := e.Pit(); err != nil {
		d.logf("%v", err)
	}
	return d.interrupted()
}
