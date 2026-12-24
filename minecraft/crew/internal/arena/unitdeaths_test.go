package arena

import (
	"context"
	"testing"
)

// totals answers each reading of the units' records with the next snapshot.
type totals struct {
	reads []map[string]UnitDamage
	err   error
}

func (t *totals) Totals(context.Context, []string) (map[string]UnitDamage, error) {
	if len(t.reads) == 0 {
		return nil, t.err
	}
	next := t.reads[0]
	if len(t.reads) > 1 {
		t.reads = t.reads[1:]
	}
	return next, nil
}

func (t *totals) Taken(context.Context, []string) (map[string]float64, error) { return nil, nil }

func deaths(n map[string]uint64) map[string]UnitDamage {
	out := map[string]UnitDamage{}
	for name, d := range n {
		out[name] = UnitDamage{Deaths: d, SessionID: "a"}
	}
	return out
}

func kittedRun(units TotalsSource, f func(*sim)) *Director {
	s := newSim()
	s.warriorUp["Rusty"] = true
	if f != nil {
		f(s)
	}
	d := newDirector(&FakeConsole{Respond: s.Exec}, testBook(wave("One", "zombie", 2, 1, 1)), newFakeClock())
	d.Warriors, d.WarriorKits, d.Units = []string{"Rusty"}, []string{"vanguard/t5"}, units
	return d
}

func TestDeathsTheDirectorMissedComeFromTheUnits(t *testing.T) {
	units := &totals{reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 7}), deaths(map[string]uint64{"Rusty": 12})}}
	result, err := kittedRun(units, nil).Run()
	if err != nil {
		t.Fatal(err)
	}
	if result.WarriorDeaths != 5 || result.DeathsSource != "units" {
		t.Errorf("result = %+v, want the 5 deaths the unit recorded", result)
	}
}

func TestAUnitThatRestartedIsReportedAsTheDirectorsCount(t *testing.T) {
	climbedBack := map[string]UnitDamage{"Rusty": {Deaths: 9, SessionID: "b"}}
	for name, units := range map[string]*totals{
		"climbed back": {reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 7}), climbedBack}},
		"count fell":   {reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 7}), deaths(map[string]uint64{"Rusty": 1})}},
		"unreadable":   {reads: []map[string]UnitDamage{deaths(map[string]uint64{"Rusty": 7}), nil}},
	} {
		result, err := kittedRun(units, nil).Run()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.DeathsSource != "director" || result.WarriorDeaths != 0 {
			t.Errorf("%s: result = %+v", name, result)
		}
	}
}
