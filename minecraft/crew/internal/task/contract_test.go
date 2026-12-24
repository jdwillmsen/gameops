package task

import (
	"slices"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

func TestTaskBodiesMatchCrewControl(t *testing.T) {
	for _, c := range slices.Concat(taskcontract.BuildCases, taskcontract.WalkCases, taskcontract.FarmCases) {
		if _, err := ParseTemplate([]byte(c.Body)); (err == nil) != c.OK {
			t.Errorf("%s: err = %v, want ok = %v", c.Name, err, c.OK)
		}
	}
}
