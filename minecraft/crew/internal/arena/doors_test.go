package arena

import (
	"errors"
	"maps"
	"testing"
)

func testDoors() []Door {
	return []Door{
		{Name: "hatch-ne", Group: "hatches", Cells: []DoorCell{{DX: 22, DY: 1, DZ: 12, Open: "trap open", Closed: "trap shut"}}},
		{Name: "hatch-sw", Group: "hatches", Cells: []DoorCell{{DX: -22, DY: 1, DZ: -12, Open: "trap open", Closed: "trap shut"}}},
		{Name: "gate-east", Group: "gates", Default: "open", Cells: []DoorCell{{DX: 62, DY: 1, DZ: -1, Open: "door open", Closed: "door shut"}}},
	}
}

// built puts the doors into the world as they stand after building.
func built(w *world) {
	for _, d := range testDoors() {
		for _, c := range d.Cells {
			b := c.Closed
			if d.Default == "open" {
				b = c.Open
			}
			w.blocks[Point{X: testOrigin.X + c.DX, Y: testOrigin.Y + c.DY, Z: testOrigin.Z + c.DZ}] = b
		}
	}
}

func door(w *world, name string) string {
	for _, d := range testDoors() {
		if d.Name == name {
			c := d.Cells[0]
			return w.get(Point{X: testOrigin.X + c.DX, Y: testOrigin.Y + c.DY, Z: testOrigin.Z + c.DZ})
		}
	}
	return ""
}

func TestDoorsOpenAndCloseByNameGroupAndAll(t *testing.T) {
	for name, want := range map[string][3]string{
		"hatch-ne": {"trap open", "trap shut", "door open"},
		"hatches":  {"trap open", "trap open", "door open"},
		"all":      {"trap open", "trap open", "door open"},
	} {
		w := newWorld()
		built(w)
		if err := w.entrance().Doors(testDoors(), name, true); err != nil {
			t.Fatal(err)
		}
		if got := [3]string{door(w, "hatch-ne"), door(w, "hatch-sw"), door(w, "gate-east")}; got != want {
			t.Errorf("open %s: %v", name, got)
		}
		if err := w.entrance().Doors(testDoors(), name, false); err != nil {
			t.Fatal(err)
		}
		if door(w, "hatch-ne") != "trap shut" || len(w.objectives) != 0 || len(w.areas) != 0 {
			t.Errorf("close %s: %q, locks %v, areas %v", name, door(w, "hatch-ne"), w.objectives, w.areas)
		}
	}
}

func TestDoorsRefuseWhatIsNotThere(t *testing.T) {
	for name, spoil := range map[string]func(w *world, e *Entrance){
		"unknown name":   func(*world, *Entrance) {},
		"another place":  func(_ *world, e *Entrance) { e.Origin.X += 100 },
		"a missing door": func(w *world, _ *Entrance) { delete(w.blocks, Point{X: 462, Y: -43, Z: 12}) },
	} {
		w := newWorld()
		built(w)
		e := w.entrance()
		spoil(w, e)
		before := w.snapshot()
		which := "hatches"
		if name == "unknown name" {
			which = "drawbridge"
		}
		if err := e.Doors(testDoors(), which, true); err == nil {
			t.Errorf("%s: no error", name)
		}
		if !maps.Equal(before, w.snapshot()) || len(w.objectives) != 0 {
			t.Errorf("%s: something changed", name)
		}
	}
}

func TestDoorsWaitForARunningShow(t *testing.T) {
	w := newWorld()
	built(w)
	var err error
	duringShow(w, func() { err = w.entrance().Doors(testDoors(), "hatches", true) })
	if perr := w.entrance().Play(nil); perr != nil {
		t.Fatal(perr)
	}
	if !errors.Is(err, ErrShowRunning) || door(w, "hatch-ne") != "trap shut" {
		t.Fatalf("err = %v, hatch %q", err, door(w, "hatch-ne"))
	}
}

func TestStopEndsAShowAndPutsTheDoorsBack(t *testing.T) {
	w := newWorld()
	built(w)
	before := w.snapshot()
	if err := w.entrance().Doors(testDoors(), "all", true); err != nil {
		t.Fatal(err)
	}
	var err error
	duringShow(w, func() { err = w.entrance().Stop(testDoors()) })
	perr := w.entrance().Play(func(*Point) {})
	if err != nil {
		t.Fatal(err)
	}
	if perr == nil {
		t.Error("a stopped show must not report success")
	}
	w.assertPutBack(t, before)
}

func TestStopAfterADeadDirector(t *testing.T) {
	w, before := abandoned(t)
	built(w)
	if err := w.entrance().Stop(testDoors()); err != nil {
		t.Fatal(err)
	}
	for _, c := range LightCells(testOrigin) {
		if w.get(c) != before[c] {
			t.Fatalf("a light is still %q", w.get(c))
		}
	}
	if len(w.objectives) != 0 || door(w, "hatch-ne") != "trap shut" {
		t.Fatalf("lock %v, hatch %q", w.objectives, door(w, "hatch-ne"))
	}
}
