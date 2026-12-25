package task

import (
	"errors"
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const (
	animalsTemplate = "tend_animals"
	// A pen wider than this is open country, where the count of adults the
	// unit can see no longer means much.
	maxPenSpan  = 32
	maxPairs    = 4
	maxCull     = 8
	defaultKeep = 4
	maxKeep     = 64
	// homePen is how far around its home a unit looks when the task names no
	// pen, and homePenRise how far above and below.
	homePen     = 12
	homePenRise = 3
)

// parseAnimals reads {"template":"tend_animals","animal":"cow","pairs":1,
// "cull":2,"keep":4,"area":{...},"chest":{...}}. At least one of pairs and
// cull is wanted. A cull needs area; feeding without one uses the ground around
// the unit's home. Without chest the unit keeps what it collects.
func parseAnimals(body []byte) (Template, error) {
	var raw struct {
		Template string `json:"template"`
		Animal   string `json:"animal"`
		Pairs    int    `json:"pairs"`
		Cull     int    `json:"cull"`
		Keep     *int   `json:"keep"`
		Area     *struct {
			Min *Chest `json:"min"`
			Max *Chest `json:"max"`
		} `json:"area"`
		Chest *Chest `json:"chest"`
	}
	if err := decodeStrict(body, &raw); err != nil {
		return Template{}, err
	}
	if !skill.IsLivestock(raw.Animal) {
		return Template{}, errors.New("animal must be cow, sheep, pig or chicken")
	}
	if raw.Pairs < 0 || raw.Pairs > maxPairs {
		return Template{}, fmt.Errorf("pairs must be 0 to %d", maxPairs)
	}
	if raw.Cull < 0 || raw.Cull > maxCull {
		return Template{}, fmt.Errorf("cull must be 0 to %d", maxCull)
	}
	if raw.Pairs == 0 && raw.Cull == 0 {
		return Template{}, errors.New("ask for pairs, cull or both")
	}
	keep := defaultKeep
	if raw.Keep != nil {
		keep = *raw.Keep
	}
	if keep < skill.MinHerd || keep > maxKeep {
		return Template{}, fmt.Errorf("keep must be %d to %d", skill.MinHerd, maxKeep)
	}
	if raw.Cull > 0 && raw.Area == nil {
		return Template{}, errors.New("cull needs an area: name the pen")
	}
	t := Template{Template: raw.Template, Animal: raw.Animal, Pairs: raw.Pairs, Cull: raw.Cull, Keep: keep, Qty: 2*raw.Pairs + raw.Cull}
	if raw.Area != nil {
		if raw.Area.Min == nil || raw.Area.Max == nil {
			return Template{}, errors.New("area needs min and max")
		}
		a := Area{Min: *raw.Area.Min, Max: *raw.Area.Max}
		if err := a.validate(); err != nil {
			return Template{}, err
		}
		if int64(a.Max.X)-int64(a.Min.X) >= maxPenSpan || int64(a.Max.Z)-int64(a.Min.Z) >= maxPenSpan {
			return Template{}, fmt.Errorf("area must span at most %d blocks in x and z", maxPenSpan)
		}
		if !a.Min.inLab() || !a.Max.inLab() {
			return Template{}, errors.New("area is outside the allowed area")
		}
		t.Area = &a
	}
	if raw.Chest != nil {
		if !raw.Chest.inLab() {
			return Template{}, errors.New("chest is outside the allowed area")
		}
		t.Chest, t.To = *raw.Chest, raw.Chest
	}
	return t, nil
}

func expandAnimals(t Template, world skill.ChestWorld, self func() belief.Snapshot, opts []skill.Option) ([]skill.Skill, error) {
	herd := skill.Herd{Animal: t.Animal, Pairs: t.Pairs, Cull: t.Cull, Keep: t.Keep}
	if t.Area != nil {
		herd.Area = skillArea(t.Area)
	} else {
		home, ok := skill.HomeOf(opts...)
		if !ok {
			return nil, errors.New("area is required: this unit has no home")
		}
		herd.Area = skill.Area{
			Min: protocol.BlockPos{home.X() - homePen, home.Y() - homePenRise, home.Z() - homePen},
			Max: protocol.BlockPos{home.X() + homePen, home.Y() + homePenRise, home.Z() + homePen},
		}
		for _, c := range []protocol.BlockPos{herd.Area.Min, herd.Area.Max} {
			if !(Chest{X: c.X(), Y: c.Y(), Z: c.Z()}).inLab() {
				return nil, errors.New("area is required: the ground around home reaches outside the allowed area")
			}
		}
	}
	tend := skill.NewTend(world, self, herd, opts...)
	out := []skill.Skill{tend}
	if t.To != nil {
		chest := protocol.BlockPos{t.To.X, t.To.Y, t.To.Z}
		out = append(out, skill.NewHerdStore(world, self, chest, tend, opts...))
	}
	return out, nil
}
