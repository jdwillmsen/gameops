package repair

import (
	"strings"
	"testing"
)

const sticky4 = `sticky_piston ["facing_direction"=4]`
const head4 = `sticky_piston_arm_collision ["facing_direction"=4]`

// compute paints the plan, then the changes a scan found over it.
func compute(t *testing.T, plan, changes string) (*Damage, Plan, Report) {
	t.Helper()
	p := ops(t, plan)
	live := append(append([]Op{}, p...), ops(t, changes)...)
	d, pl, rep, err := Compute(p, OpsReader{Ops: live}, testLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	return d, pl, rep
}

func TestExpectedToVary(t *testing.T) {
	plan := strings.Join([]string{
		"fill -310 50 -760 -300 50 -760 air",
		"setblock -310 50 -760 " + sticky4,
		"setblock -305 50 -760 lit_furnace",
		"setblock -304 50 -760 lit_smoker",
		"setblock -303 50 -760 lit_blast_furnace",
	}, "\n")
	for _, c := range []struct {
		name, changes, kind string
		damaged             int
	}{
		{"head in front of its piston", "setblock -309 50 -760 " + head4, ExpectedPistonHead, 0},
		{"head away from a piston", "setblock -307 50 -760 " + head4, "", 1},
		{"head facing another way", `setblock -309 50 -760 sticky_piston_arm_collision ["facing_direction"=5]`, "", 1},
		{"furnace gone out", "setblock -305 50 -760 furnace", ExpectedFurnaceOut, 0},
		{"smoker gone out", "setblock -304 50 -760 smoker", ExpectedFurnaceOut, 0},
		{"blast furnace gone out", "setblock -303 50 -760 blast_furnace", ExpectedFurnaceOut, 0},
		{"furnace gone out, scanned with its direction", `setblock -305 50 -760 furnace ["minecraft:cardinal_direction"="north"]`, ExpectedFurnaceOut, 0},
		{"wrong furnace", "setblock -303 50 -760 furnace", "", 1},
		{"furnace missing", "setblock -305 50 -760 air", "", 1},
	} {
		d, p, rep := compute(t, plan, c.changes)
		if rep.Damaged != c.damaged {
			t.Errorf("%s: %d damaged, want %d", c.name, rep.Damaged, c.damaged)
		}
		if c.kind == "" {
			if rep.Expected != 0 {
				t.Errorf("%s: %d classed expected, want none", c.name, rep.Expected)
			}
			continue
		}
		if rep.Expected != 1 || rep.ByExpected[c.kind] != 1 || len(d.Rects) != 0 || len(p.Repairs) != 0 {
			t.Errorf("%s: expected %d %v, repairs %v", c.name, rep.Expected, rep.ByExpected, p.Repairs)
		}
		if ExpectedReasons[c.kind] == "" {
			t.Errorf("%s: kind %q has no stated reason", c.name, c.kind)
		}
	}
	if len(ExpectedReasons) != 2 {
		t.Errorf("the expected list has %d kinds; each one needs a case here", len(ExpectedReasons))
	}
}

func TestIgnoredStatesAreNotDamageWhenThePlanUsesBothValues(t *testing.T) {
	plan := `setblock -310 50 -760 lever ["lever_direction"="north","open_bit"=true]
setblock -309 50 -760 lever ["lever_direction"="north","open_bit"=false]`
	m := NewMatcher(ops(t, plan))
	for x, open := range map[int]string{-310: "true", -309: "false"} {
		got := m.Canonical("lever", map[string]string{"lever_direction": `"north"`, "open_bit": open})
		_, _, rep := compute(t, plan, "setblock "+itoa(x)+" 50 -760 "+got)
		if rep.Damaged != 0 {
			t.Errorf("lever at %d reported damaged: %v", x, rep.Top)
		}
	}
}

func TestLitFurnaceTheScanFindsLitIsNotDamage(t *testing.T) {
	m := NewMatcher(ops(t, "setblock 0 50 0 lit_furnace\nsetblock 1 50 0 furnace"))
	if got := m.Canonical("minecraft:lit_furnace", nil); got != "lit_furnace" {
		t.Errorf("canonical = %q", got)
	}
	_, _, rep := compute(t, "setblock -310 50 -760 furnace", "setblock -310 50 -760 lit_furnace")
	if rep.Damaged != 0 {
		t.Errorf("a burning furnace planned unlit is damage: %v", rep.Top)
	}
}

// Two sources side by side refill each other, so a flood has to go in one fill.
func TestAFloodIsDrainedInOneCommand(t *testing.T) {
	_, p, rep := compute(t, "fill -310 50 -762 -300 50 -758 air\nsetblock -306 50 -760 water",
		"fill -309 50 -761 -307 50 -759 water\nsetblock -306 50 -759 water")
	if rep.Damaged != 10 {
		t.Fatalf("%d damaged", rep.Damaged)
	}
	if want := "fill -309 50 -761 -306 50 -759 air replace water"; p.Repairs[0] != want {
		t.Errorf("first repair %q, want %q", p.Repairs[0], want)
	}
	if last := p.Repairs[len(p.Repairs)-1]; last != "setblock -306 50 -760 water" {
		t.Errorf("planned water inside the drained box is not put back: %q", last)
	}
}

func TestASingleWetCellIsStillDrainedByFill(t *testing.T) {
	_, p, _ := compute(t, "fill -310 50 -762 -300 50 -758 air", "setblock -305 50 -760 water")
	if want := "fill -305 50 -760 -305 50 -760 air replace water"; p.Repairs[0] != want {
		t.Errorf("first repair %q, want %q", p.Repairs[0], want)
	}
}
