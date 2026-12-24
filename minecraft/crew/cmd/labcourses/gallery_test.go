package main

import (
	"strings"
	"testing"
)

func TestGalleryShowsEveryBlueprintOnItsOwnLabelledPad(t *testing.T) {
	plots, err := galleryPlots()
	if err != nil {
		t.Fatal(err)
	}
	if len(plots) < 20 {
		t.Fatalf("%d blueprints, want at least 20", len(plots))
	}
	kinds := map[string]int{}
	for _, p := range plots {
		kinds[p.bp.Kind]++
		if p.ox < p.x || p.oz <= p.z || p.ox+p.bp.Size.X > p.x+galleryPad || p.oz+p.bp.Size.Z > p.z+galleryPad {
			t.Errorf("%s leaves its pad or covers its label", p.bp.Name)
		}
	}
	for kind, least := range map[string]int{"house": 6, "redstone": 6, "farm": 4, "infrastructure": 4} {
		if kinds[kind] < least {
			t.Errorf("%d %s blueprints, want at least %d", kinds[kind], kind, least)
		}
	}
	var b builder
	buildGallery(&b)
	labels := 0
	for _, c := range b.cmds {
		if strings.HasPrefix(c, "summon armor_stand") {
			labels++
		}
	}
	if labels != len(plots) {
		t.Errorf("%d labels for %d pads", labels, len(plots))
	}
}
