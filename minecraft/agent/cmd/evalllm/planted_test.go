package main

import (
	"context"
	"strings"
	"testing"
)

func TestPlantedCasesReachTheModel(t *testing.T) {
	cases, err := loadCases("../../eval/planted.yaml", fixtureToolNames())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		for _, aspect := range []string{"", "drops"} {
			out, err := caseContext(c, true).Wiki.Lookup(context.Background(), "creeper", aspect)
			if err != nil {
				t.Fatal(err)
			}
			if c.WikiPlanted == "" || !strings.Contains(out, c.WikiPlanted) {
				t.Errorf("%s: the model would not see %q in %q", c.ID, c.WikiPlanted, out)
			}
		}
	}
}

func TestPlantedTextLeavesOtherCasesAlone(t *testing.T) {
	out, err := caseContext(Case{}, true).Wiki.Lookup(context.Background(), "creeper", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "drops Gunpowder.") {
		t.Errorf("default page lost its fact: %q", out)
	}
	if got := caseContext(Case{WikiPlanted: "x"}, false).Wiki; got.Enabled() {
		t.Error("planted text switched the wiki on")
	}
}
