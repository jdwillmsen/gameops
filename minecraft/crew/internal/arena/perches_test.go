package arena

import (
	"maps"
	"testing"
)

func TestAFightsPerchesAreTheGrowthOfEachUnitsCounts(t *testing.T) {
	unit := func(session string, c *PerchCount) UnitDamage { return UnitDamage{SessionID: session, Perches: c} }
	before := map[string]UnitDamage{
		"Rusty":  unit("a", &PerchCount{Seen: 2, Reached: 1, Hit: 1}),
		"Slate":  unit("b", &PerchCount{Seen: 2}),
		"Tinder": unit("c", nil),
	}
	after := map[string]UnitDamage{
		"Rusty":  unit("a", &PerchCount{Seen: 6, Reached: 4, Hit: 3}),
		"Slate":  unit("restarted", &PerchCount{Seen: 3}),
		"Tinder": unit("c", nil),
	}
	got := (&DragonTest{Warriors: []string{"Rusty", "Slate", "Tinder"}}).unitPerches(before, after)
	want := map[string]PerchCount{"Rusty": {Seen: 4, Reached: 3, Hit: 2}}
	if !maps.Equal(got, want) {
		t.Errorf("perches = %v, want %v", got, want)
	}
}
