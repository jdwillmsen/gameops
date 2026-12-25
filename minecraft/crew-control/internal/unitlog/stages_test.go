package unitlog

import (
	"os"
	"strings"
	"testing"
)

const crewSession = "../../../crew/cmd/crew/main.go"

// The other half of crew's own check of these, which does not run when only
// this list changes.
func TestJoinedStagesAreErrorsCrewReturns(t *testing.T) {
	src, err := os.ReadFile(crewSession)
	if err != nil {
		t.Fatalf("crew's session code is not at %s any more; point this test at it: %v", crewSession, err)
	}
	if !strings.Contains(string(src), "func session(") {
		t.Fatalf("%s no longer holds session; point this test at the file that does", crewSession)
	}
	if len(joinedStages) == 0 {
		t.Fatal("joinedStages is empty, so this checks nothing")
	}
	for _, stage := range joinedStages {
		if !strings.Contains(string(src), `fmt.Errorf("`+stage) {
			t.Errorf("joinedStages lists %q, which crew does not return", stage)
		}
	}
}
