package work

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

func TestTaskBodiesMatchTheUnit(t *testing.T) {
	for _, c := range append(taskcontract.BuildCases, taskcontract.WalkCases...) {
		if err := validateTemplate([]byte(c.Body)); (err == nil) != c.OK {
			t.Errorf("%s: err = %v, want ok = %v", c.Name, err, c.OK)
		}
	}
}
