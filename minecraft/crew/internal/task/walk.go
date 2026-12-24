package task

import (
	"errors"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

const (
	comeTemplate       = "come"
	followTemplate     = "follow"
	returnHomeTemplate = "return_home"
	// homeWithin is how close to the home cell counts as back.
	homeWithin = 2.0
)

var errNoHome = errors.New("no home is configured for this unit")

func parsePlayer(body []byte) (Template, error) {
	var raw taskcontract.Player
	if err := decodeStrict(body, &raw); err != nil {
		return Template{}, err
	}
	if err := raw.Check(); err != nil {
		return Template{}, err
	}
	return Template{Template: raw.Template, Player: &raw}, nil
}

func parseReturnHome(body []byte) (Template, error) {
	var raw taskcontract.ReturnHome
	if err := decodeStrict(body, &raw); err != nil {
		return Template{}, err
	}
	return Template{Template: raw.Template}, nil
}

func expandWalk(t Template, world skill.ChestWorld, self func() belief.Snapshot, opts []skill.Option) ([]skill.Skill, error) {
	if t.Template == returnHomeTemplate {
		home, ok := skill.HomeOf(opts...)
		if !ok {
			return nil, errNoHome
		}
		return []skill.Skill{skill.NewGoHome(world, self, home, homeWithin, opts...)}, nil
	}
	p := t.Player
	return []skill.Skill{skill.NewPlayerWalk(world, self, p.Player, t.Template == followTemplate, p.MaxDistance, p.MaxSeconds, opts...)}, nil
}
