package colosseum

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

func TestPlanAndLayoutLoad(t *testing.T) {
	ops, err := Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) < 1000 {
		t.Fatalf("plan has %d ops", len(ops))
	}
	l, err := Layout()
	if err != nil {
		t.Fatal(err)
	}
	if l.Center.X != -300 || l.Center.Z != -758 {
		t.Errorf("layout centred %d,%d", l.Center.X, l.Center.Z)
	}
}

// The committed plan must be what the generator writes today. Regenerate with
// `go generate ./internal/repair/colosseum`.
func TestCommittedPlanMatchesTheGenerator(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	if err := exec.Command(py, "-c", "import numpy").Run(); err != nil {
		t.Skip("numpy is not installed")
	}
	dir := t.TempDir()
	out, err := exec.Command(py, "-I", filepath.Join("..", "..", "..", "lab", "colosseum", "colosseum.py"), dir).CombinedOutput()
	if err != nil {
		t.Fatalf("generator: %v\n%s", err, out)
	}
	var want []byte
	for _, name := range []string{"clear.cmds", "build.cmds"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, b...)
	}
	zr, err := gzip.NewReader(bytes.NewReader(planGz))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("colosseum.cmds.gz differs from the generator's output; run go generate ./internal/repair/colosseum")
	}
	layout, err := os.ReadFile(filepath.Join(dir, "layout.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(layout, layoutJSON) {
		t.Error("layout.json differs from the generator's output; run go generate ./internal/repair/colosseum")
	}
}

// A repair puts back what the plan states, so the plan has to hold the floor
// the lift and the show's lights are cut into.
func TestPlanCarriesTheBossEntrance(t *testing.T) {
	ops, err := Plan()
	if err != nil {
		t.Fatal(err)
	}
	l, err := Layout()
	if err != nil {
		t.Fatal(err)
	}
	if l.Lift == nil || *l.Lift != (arena.Point{X: -300, Y: 63, Z: -758}) {
		t.Fatalf("lift = %v", l.Lift)
	}
	o := l.Origin()
	pal := repair.NewPalette()
	g := repair.NewGrid(repair.Box{X0: o.X - 53, Y0: o.Y - 3, Z0: o.Z - 53, X1: o.X + 53, Y1: o.Y, Z1: o.Z + 53})
	repair.Paint(g, pal, ops)
	solid := func(x, y, z int) {
		t.Helper()
		if id := g.At(x, y, z); id == repair.Unknown || repair.IsAir(pal.Name(id)) {
			t.Errorf("no planned block at %d %d %d", x, y, z)
		}
	}
	for dx := -1; dx <= 1; dx++ {
		for dz := -1; dz <= 1; dz++ {
			for dy := -3; dy <= 0; dy++ {
				solid(o.X+dx, o.Y+dy, o.Z+dz)
			}
		}
	}
	for _, c := range arena.LightCells(o) {
		solid(c.X, c.Y, c.Z)
	}
}

func TestPlanCarriesThePit(t *testing.T) {
	ops, err := Plan()
	if err != nil {
		t.Fatal(err)
	}
	l, err := Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := arena.PitCentre(l.Origin())
	pal := repair.NewPalette()
	g := repair.NewGrid(repair.Box{X0: p.X - 2, Y0: p.Y - 3, Z0: p.Z - 2, X1: p.X + 2, Y1: p.Y, Z1: p.Z + 2})
	repair.Paint(g, pal, ops)
	for x := p.X - 2; x <= p.X+2; x++ {
		for z := p.Z - 2; z <= p.Z+2; z++ {
			for y := p.Y - 3; y <= p.Y; y++ {
				if id := g.At(x, y, z); id == repair.Unknown || repair.IsAir(pal.Name(id)) {
					t.Errorf("no planned block at %d %d %d", x, y, z)
				}
			}
		}
	}
}
