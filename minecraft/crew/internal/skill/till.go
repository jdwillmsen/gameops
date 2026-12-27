package skill

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// tillWaitTicks is how long a plot whose chunk has not arrived is waited for.
	tillWaitTicks = 100
	// tillNamed bounds the cells a summary names, so it stays readable.
	tillNamed = 6
)

// Till makes a new field of the soil already standing in a box: it hoes each
// bed and sows it, with the hoe and seed taken from a chest. The builder does
// the work; Till only chooses the cells, because a builder clears whatever
// stands where its plan says something else.
type Till struct {
	*Build
	world path.Blocks
	plot  Area
	crop  string

	chosen bool
	waited int
	// beds are the crop cells to plant, and left why the others are not among
	// them.
	beds   []protocol.BlockPos
	left   []string
	report string
}

// NewTill plants crop over the plot, whose y range holds the crop cells.
func NewTill(world path.Blocks, self func() belief.Snapshot, plot Area, crop string, chest protocol.BlockPos, opts ...Option) Skill {
	b := NewBuild(world, self, BuildSpec{Materials: &chest}, opts...)
	b.groundwork = true
	return &Till{Build: b, world: world, plot: plot, crop: crop}
}

func (t *Till) Name() string { return "till" }

// Report names the cells left unplanted, once the run is over.
func (t *Till) Report() (string, bool) { return t.report, t.report != "" }

func (t *Till) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Failed, err
	}
	if !t.chosen {
		if !t.loaded() && t.waited < tillWaitTicks {
			t.waited++
			p := a.Pose()
			if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
				return Failed, err
			}
			return Running, nil
		}
		t.choose()
	}
	if len(t.beds) > 0 {
		if st, err := t.Build.Step(ctx, a); st != Done {
			return st, err
		}
	}
	t.summarise()
	return Done, nil
}

// columns calls f for each column of the plot.
func (t *Till) columns(f func(x, z int32)) {
	for z := t.plot.Min.Z(); z <= t.plot.Max.Z(); z++ {
		for x := t.plot.Min.X(); x <= t.plot.Max.X(); x++ {
			f(x, z)
		}
	}
}

func (t *Till) loaded() bool {
	all := true
	t.columns(func(x, z int32) {
		for y := t.plot.Min.Y() - 1; y <= t.plot.Max.Y(); y++ {
			if _, known := t.world.Block(protocol.BlockPos{x, y, z}); !known {
				all = false
			}
		}
	})
	return all
}

// choose takes the columns with soil to hoe and nothing but grass or the crop
// itself over it. A water column is the plot's own and is not a bed.
func (t *Till) choose() {
	t.chosen = true
	t.columns(func(x, z int32) {
		var at protocol.BlockPos
		soil, over, known := "air", "", false
		// The highest cell of the range with something other than growth under it
		// is the bed.
		for y := t.plot.Max.Y(); y >= t.plot.Min.Y(); y-- {
			at = protocol.BlockPos{x, y, z}
			soil, known = t.world.Block(below(at))
			over, _ = t.world.Block(at)
			if !known || soil != "air" && soil != t.crop && !grasses[soil] {
				break
			}
		}
		switch {
		case !known:
			t.leave(at, "not loaded")
		case soil == "water" || soil == "flowing_water":
		case soil != "dirt" && soil != "grass_block" && soil != "farmland":
			t.leave(at, soil+" is not soil")
		case over != "air" && over != t.crop && !grasses[over]:
			t.leave(at, over+" is in the way")
		default:
			t.beds = append(t.beds, at)
		}
	})
	for _, at := range t.beds {
		t.spec.Cells = append(t.spec.Cells, BuildCell{Pos: below(at), Block: "farmland"})
	}
	for _, at := range t.beds {
		t.spec.Cells = append(t.spec.Cells, BuildCell{Pos: at, Block: t.crop})
	}
}

func (t *Till) leave(at protocol.BlockPos, why string) {
	t.left = append(t.left, fmt.Sprintf("%d,%d,%d (%s)", at.X(), at.Y(), at.Z(), why))
}

// summarise reads the field back, since the builder counts blocks and names no
// cell.
func (t *Till) summarise() {
	total := len(t.beds) + len(t.left)
	planted := 0
	for _, at := range t.beds {
		switch {
		case !t.is(below(at), "farmland"):
			t.leave(at, "not tilled")
		case !t.is(at, t.crop):
			t.leave(at, "not planted")
		default:
			planted++
		}
	}
	t.report = fmt.Sprintf("planted %d of %d", planted, total)
	if n := len(t.left); n > 0 {
		t.report += "; left " + strings.Join(t.left[:min(n, tillNamed)], ", ")
		if n > tillNamed {
			t.report += fmt.Sprintf(" and %d more", n-tillNamed)
		}
	}
	if lacking := t.rep.Lacking; len(lacking) > 0 {
		t.report += "; lacking " + strings.Join(slices.Sorted(maps.Keys(lacking)), ", ")
	}
	if t.log != nil {
		t.log.Info("till_done", map[string]any{"planted": planted, "left": len(t.left)})
	}
}

func (t *Till) is(at protocol.BlockPos, name string) bool {
	found, known := t.world.Block(at)
	return known && found == name
}
