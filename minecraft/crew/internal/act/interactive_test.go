package act

import "testing"

func TestABlockWhoseSettingAClickChangesIsNeverClickedToPlace(t *testing.T) {
	for _, name := range []string{"unpowered_repeater", "powered_repeater", "unpowered_comparator", "powered_comparator",
		"noteblock", "daylight_detector", "daylight_detector_inverted"} {
		if !Interactive(name) {
			t.Errorf("%s would be clicked as a support", name)
		}
	}
}
