package task

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

func TestBuildTaskMatchesCrewControl(t *testing.T) {
	for _, c := range taskcontract.BuildCases {
		if _, err := ParseTemplate([]byte(c.Body)); (err == nil) != c.OK {
			t.Errorf("%s: err = %v, want ok = %v", c.Name, err, c.OK)
		}
	}
}
