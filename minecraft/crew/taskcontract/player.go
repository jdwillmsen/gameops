package taskcontract

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Limits of a walk to a player. The time is under the unit's task timeout, so
// a follow ends by its own rule and not as a failure.
const (
	MaxPlayerName      = 32
	DefaultPlayerRange = 32
	MaxPlayerRange     = 64
	DefaultPlayerSecs  = 120
	MaxPlayerSecs      = 600
)

// Player is the come and follow body. A zero limit takes its default.
type Player struct {
	Template    string `json:"template"`
	Player      string `json:"player"`
	MaxDistance int    `json:"max_distance"`
	MaxSeconds  int    `json:"max_seconds"`
}

// Check applies the limits. Its messages name no value.
func (p *Player) Check() error {
	if p.Player == "" || len([]rune(p.Player)) > MaxPlayerName || strings.ContainsFunc(p.Player, unicode.IsControl) {
		return errors.New("player must be a name of 1 to 32 characters")
	}
	if p.MaxDistance == 0 {
		p.MaxDistance = DefaultPlayerRange
	}
	if p.MaxSeconds == 0 {
		p.MaxSeconds = DefaultPlayerSecs
	}
	if p.MaxDistance < 1 || p.MaxDistance > MaxPlayerRange {
		return fmt.Errorf("max_distance must be 1 to %d", MaxPlayerRange)
	}
	if p.MaxSeconds < 1 || p.MaxSeconds > MaxPlayerSecs {
		return fmt.Errorf("max_seconds must be 1 to %d", MaxPlayerSecs)
	}
	return nil
}

// ReturnHome is the return_home body. Where home is belongs to the unit's own
// configuration, so a task cannot name a place.
type ReturnHome struct {
	Template string `json:"template"`
}

// WalkCases are run by both sides' tests.
var WalkCases = []Case{
	{"come", `{"template":"come","player":"Alex Smith"}`, true},
	{"follow with limits", `{"template":"follow","player":"Alex","max_distance":64,"max_seconds":600}`, true},
	{"return home", `{"template":"return_home"}`, true},
	{"no player", `{"template":"come"}`, false},
	{"long player", `{"template":"come","player":"abcdefghijklmnopqrstuvwxyzabcdefg"}`, false},
	{"control character", `{"template":"follow","player":"a\nb"}`, false},
	{"distance over", `{"template":"follow","player":"Alex","max_distance":65}`, false},
	{"distance negative", `{"template":"follow","player":"Alex","max_distance":-1}`, false},
	{"time over", `{"template":"follow","player":"Alex","max_seconds":601}`, false},
	{"position instead of a name", `{"template":"come","player":"Alex","to":{"x":0,"y":64,"z":0}}`, false},
	{"home with a place", `{"template":"return_home","to":{"x":0,"y":64,"z":0}}`, false},
}
