package arena

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
)

func unitSaw(session string, count uint64, latest ...Perch) UnitDamage {
	return UnitDamage{SessionID: session, Perches: &UnitPerches{Count: count, Latest: latest}}
}

func TestAFightsPerchesAreThoseNewSinceItBegan(t *testing.T) {
	old := Perch{N: 1, From: 1, To: 2, Portal: true, Reached: true}
	before := map[string]UnitDamage{"Rusty": unitSaw("a", 1, old), "Slate": unitSaw("b", 0)}
	after := map[string]UnitDamage{
		"Rusty": unitSaw("a", 4, old,
			Perch{N: 2, From: 10_000, To: 20_000, Portal: true, Reached: true, Hit: true},
			Perch{N: 3, From: 60_000, To: 65_000, Portal: true},
			Perch{N: 4, From: 90_000, To: 95_000}),
		"Slate": unitSaw("b", 2,
			Perch{N: 1, From: 10_500, To: 19_000, Portal: true},
			Perch{N: 2, From: 61_000, To: 66_000, Portal: true}),
	}
	test := &DragonTest{Warriors: []string{"Rusty", "Slate"}}
	got, squad := test.unitPerches(before, after)
	want := map[string]PerchCount{"Rusty": {Seen: 2, Reached: 1, Hit: 1, Elsewhere: 1}, "Slate": {Seen: 2}}
	if !maps.Equal(got, want) {
		t.Errorf("perches = %v, want %v", got, want)
	}
	if squad == nil || *squad != (SquadPerches{Seen: 2, NobodyReached: 1, Elsewhere: 1}) {
		t.Errorf("squad = %+v", squad)
	}

	after["Slate"] = unitSaw("restarted", 2)
	if got, squad := test.unitPerches(before, after); len(got) != 1 || squad != nil {
		t.Errorf("with a restarted unit: %v, %+v", got, squad)
	}
}

func TestPerchesAreReadFromAUnitsState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"session_id":"a","tasks":{"fight":{"total":{"perches_seen":2,"perches_elsewhere":1},"perches":[{"n":3,"from":5,"to":9,"portal":true,"reached":true,"hit":true}]}}}`
		if r.URL.Path == "/Slate" {
			body = `{"session_id":"b","tasks":{"fight":{"total":{}}}}`
		}
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	src, err := NewHTTPDamage(srv.URL + "/{name}")
	if err != nil {
		t.Fatal(err)
	}
	got, err := src.Totals(context.Background(), []string{"Rusty", "Slate"})
	if err != nil {
		t.Fatal(err)
	}
	p := got["Rusty"].Perches
	if p == nil || p.Count != 3 || len(p.Latest) != 1 || p.Latest[0] != (Perch{N: 3, From: 5, To: 9, Portal: true, Reached: true, Hit: true}) {
		t.Errorf("Rusty's perches = %+v", p)
	}
	if got["Slate"].Perches != nil {
		t.Errorf("a unit that reports none reads as %+v", got["Slate"].Perches)
	}
}

func TestADragonRunsRecordCarriesItsPerches(t *testing.T) {
	read := func(count uint64, latest ...Perch) map[string]UnitDamage {
		out := map[string]UnitDamage{}
		for _, name := range []string{"Rusty", "Slate", "Tinder"} {
			out[name] = unitSaw("a", count, latest...)
		}
		return out
	}
	s := newEndSim()
	s.natural = 1
	d := newDragonTest(&FakeConsole{Respond: s.Exec})
	d.Units = &totals{reads: []map[string]UnitDamage{read(0), read(1, Perch{N: 1, From: 1, To: 9, Portal: true})}}
	recs, err := d.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Perches["Tinder"] != (PerchCount{Seen: 1}) {
		t.Fatalf("records = %+v", recs)
	}
	if got := recs[0].SquadPerches; got == nil || *got != (SquadPerches{Seen: 1, NobodyReached: 1}) {
		t.Errorf("squad = %+v", got)
	}
}
