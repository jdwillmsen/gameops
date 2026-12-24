package work

import (
	"slices"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

func TestTaskBodiesMatchTheUnit(t *testing.T) {
	for _, c := range slices.Concat(taskcontract.BuildCases, taskcontract.WalkCases, taskcontract.FarmCases) {
		if err := validateTemplate([]byte(c.Body)); (err == nil) != c.OK {
			t.Errorf("%s: err = %v, want ok = %v", c.Name, err, c.OK)
		}
	}
}
