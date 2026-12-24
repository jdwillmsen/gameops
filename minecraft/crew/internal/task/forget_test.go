package task

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const forgetID = "aaaaaaaaaaaaaaaa"

// forgetHarness runs the real remove_scaffold expansion over a record of one
// block, beside fake skills for every other template.
func forgetHarness(t *testing.T) (*harness, *scaffold.Journal) {
	t.Helper()
	j, err := scaffold.Open(filepath.Join(t.TempDir(), "unit.json"))
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld("lab")
	if err := j.Add(0, [3]int32{4, 1, 4}, "netherrack"); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, time.Hour, 100)
	fakes := h.r.newSkills
	h.r.newSkills = func(tmpl Template) ([]skill.Skill, error) {
		if tmpl.Template == removeScaffoldTemplate {
			return Expand(tmpl, nil, h.r.self, skill.WithScaffold(j))
		}
		return fakes(tmpl)
	}
	return h, j
}

func TestForgetSubmittedDuringATaskWaitsForItsTurn(t *testing.T) {
	h, j := forgetHarness(t)
	running, err := h.r.Submit(Template{Template: "gather_and_deposit"})
	if err != nil {
		t.Fatal(err)
	}
	h.tick(2)
	if _, err := h.r.Submit(Template{Template: removeScaffoldTemplate, Forget: true}); err != nil {
		t.Fatal(err)
	}
	h.tick(2)
	if n := len(j.Standing(0)); n != 1 {
		t.Fatalf("%d recorded while another task still runs, want 1", n)
	}
	if _, err := h.r.Cancel(running.ID); err != nil {
		t.Fatal(err)
	}
	h.tick(4)
	if n := len(j.Standing(0)); n != 0 {
		t.Errorf("%d recorded after the forget ran", n)
	}
}

func TestARejectedForgetLeavesTheRecord(t *testing.T) {
	h, j := forgetHarness(t)
	if _, err := h.r.SubmitAs(forgetID, Template{Template: "gather_and_deposit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.r.SubmitAs(forgetID, Template{Template: removeScaffoldTemplate, Forget: true}); err == nil {
		t.Fatal("a duplicate id was accepted")
	}
	if n := len(j.Standing(0)); n != 1 {
		t.Errorf("%d recorded after a rejected submit, want 1", n)
	}
}
