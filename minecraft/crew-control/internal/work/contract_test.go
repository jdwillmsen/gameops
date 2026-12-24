package work

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/taskcontract"
)

func TestBuildTaskMatchesTheUnit(t *testing.T) {
	for _, c := range taskcontract.BuildCases {
		if err := validateTemplate([]byte(c.Body)); (err == nil) != c.OK {
			t.Errorf("%s: err = %v, want ok = %v", c.Name, err, c.OK)
		}
	}
}
