package task

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const penJSON = `"area":{"min":{"x":0,"y":64,"z":0},"max":{"x":12,"y":66,"z":12}}`

func TestParseAnimals(t *testing.T) {
	got, err := ParseTemplate([]byte(`{"template":"tend_animals","animal":"cow","pairs":2,"cull":3,` + penJSON + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Keep != defaultKeep || got.Qty != 7 || got.Area == nil || got.To != nil {
		t.Fatalf("parsed %+v", got)
	}
	for name, body := range map[string]string{
		"unknown animal": `"animal":"villager","cull":1`,
		"nothing asked":  `"animal":"cow"`,
		"keep one":       `"animal":"cow","cull":1,"keep":1`,
		"keep zero":      `"animal":"cow","cull":1,"keep":0`,
		"cull too many":  `"animal":"cow","cull":9`,
		"pairs negative": `"animal":"cow","pairs":-1,"cull":1`,
		"wide pen":       `"animal":"cow","cull":1,"area":{"min":{"x":0,"y":64,"z":0},"max":{"x":32,"y":64,"z":8}}`,
		"pen outside":    `"animal":"cow","cull":1,"area":{"min":{"x":498,"y":64,"z":0},"max":{"x":500,"y":64,"z":8}}`,
		"extra field":    `"animal":"cow","cull":1,"qty":3,` + penJSON,
		"cull no pen":    `"animal":"cow","cull":1`,
	} {
		if _, err := ParseTemplate([]byte(`{"template":"tend_animals",` + body + `}`)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Nothing but a task that names it tends animals, and one with no pen uses the
// ground around home, or is refused by a unit that has none.
func TestExpandAnimals(t *testing.T) {
	tpl, err := ParseTemplate([]byte(`{"template":"tend_animals","animal":"sheep","pairs":1,"chest":{"x":1,"y":64,"z":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	self := func() belief.Snapshot { return belief.Snapshot{} }
	if _, err := Expand(tpl, nil, self); err == nil {
		t.Fatal("expanded with no pen and no home")
	}
	got, err := Expand(tpl, nil, self, skill.WithHome(protocol.BlockPos{0, 64, 0}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name() != "tend_animals" || got[1].Name() != "herd_store" {
		t.Fatalf("skills %v", got)
	}
	for _, edge := range []protocol.BlockPos{{499, 64, 0}, {-500, 64, 0}, {0, 64, 499}, {0, 320, 0}} {
		if _, err := Expand(tpl, nil, self, skill.WithHome(edge)); err == nil {
			t.Errorf("home %v: pen reaches outside the allowed area", edge)
		}
	}
}
