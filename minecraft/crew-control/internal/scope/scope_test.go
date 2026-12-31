package scope

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func source() *Source {
	return &Source{
		Worlds: func() []World { return []World{{ID: "alpha"}, {ID: "beta", Private: true}} },
		UnitWorld: func(id string) (string, bool) {
			w, ok := map[string]string{"crew-01": "alpha", "crew-02": "beta"}[id]
			return w, ok
		},
		Signed: func(r *http.Request) bool { return r.Header.Get("X-Op") != "" },
	}
}

func get(url string, signed bool) *http.Request {
	r := httptest.NewRequest("GET", url, nil)
	if signed {
		r.Header.Set("X-Op", "1")
	}
	return r
}

func TestScope(t *testing.T) {
	for _, tt := range []struct {
		name     string
		url      string
		signed   bool
		one, two bool
		gone     bool
		mixed    bool
	}{
		{name: "anonymous never sees a private world", url: "/", one: true},
		{name: "anonymous asking for it gets nothing", url: "/?world=beta"},
		{name: "operator sees all", url: "/", signed: true, one: true, two: true, gone: true, mixed: true},
		{name: "operator narrows", url: "/?world=beta", signed: true, two: true},
		{name: "a malformed world matches nothing", url: "/?world=..", signed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := source().Of(get(tt.url, tt.signed))
			if got := s.Unit("crew-01"); got != tt.one {
				t.Errorf("crew-01 = %v", got)
			}
			if got := s.Unit("crew-02"); got != tt.two {
				t.Errorf("crew-02 = %v", got)
			}
			// A unit nothing knows the world of may have been in a private one.
			if got := s.Unit("crew-99"); got != tt.gone {
				t.Errorf("unknown unit = %v", got)
			}
			if got := s.Mixed(); got != tt.mixed {
				t.Errorf("mixed = %v", got)
			}
		})
	}
}

func TestRowPrefersTheRowsWorld(t *testing.T) {
	s := source().Of(get("/", false))
	if s.Row("crew-01", "beta") {
		t.Error("a row recorded in a private world showed after the unit moved out")
	}
	if !s.Row("crew-02", "alpha") || !s.Row("crew-01", "") || s.Row("crew-02", "") {
		t.Error("row visibility")
	}
}

func TestNothingConfiguredShowsEverything(t *testing.T) {
	var f Func
	s := f.Of(get("/", false))
	if !s.Unit("crew-99") || !s.World("x") || s.Mixed() {
		t.Error("an unset scope must not filter")
	}
}

// A world taken out of the registry says nothing about who it was for, so its
// history stays with operators.
func TestAnUndeclaredWorldIsPrivate(t *testing.T) {
	src := &Source{
		Worlds:    func() []World { return []World{{ID: "alpha"}} },
		UnitWorld: func(id string) (string, bool) { return "beta", id == "crew-02" },
		Signed:    func(r *http.Request) bool { return r.Header.Get("X-Op") != "" },
	}
	anon, op := src.Of(get("/", false)), src.Of(get("/", true))
	if anon.All() || anon.World("beta") || anon.Unit("crew-02") || anon.Row("crew-01", "beta") {
		t.Error("an undeclared world showed to an anonymous reader")
	}
	// A unit removed from a world still declared public keeps its history.
	if !anon.Row("crew-09", "alpha") {
		t.Error("a row of a public world was hidden")
	}
	if !op.All() || !op.World("beta") || !op.Unit("crew-02") {
		t.Error("an operator lost sight of an undeclared world")
	}
}

// With the one lab, rows from before worlds were recorded name none, and
// nothing may know of the unit any more.
func TestARowWithNoWorldBelongsToTheDefaultWorld(t *testing.T) {
	src := &Source{
		Worlds:    func() []World { return []World{{ID: "crew-lab"}} },
		UnitWorld: func(string) (string, bool) { return "", false },
	}
	if s := src.Of(get("/", false)); !s.Row("crew-09", "") || !s.Unit("crew-09") {
		t.Error("today's single world hid its own history")
	}
}

func TestAnEmptyWorldParameterNarrowsNothing(t *testing.T) {
	if s := source().Of(get("/?world=", false)); !s.World("alpha") || s.Asked() != "" {
		t.Error("world= with no value blanked the answer")
	}
}

// Narrowing to the default world leaves no world unseen by the reader, so a
// unit nothing knows the world of is still taken to be in it.
func TestAskingForTheDefaultWorldKeepsAnUnknownUnit(t *testing.T) {
	src := &Source{
		Worlds:    func() []World { return []World{{ID: "crew-lab"}, {ID: "fwb"}} },
		UnitWorld: func(string) (string, bool) { return "", false },
		Signed:    func(r *http.Request) bool { return r.Header.Get("X-Op") != "" },
	}
	for name, signed := range map[string]bool{"anonymous": false, "operator": true} {
		if !src.Of(get("/?world=crew-lab", signed)).Unit("crew-99") {
			t.Errorf("%s lost an unknown unit by asking for the default world", name)
		}
		if src.Of(get("/?world=fwb", signed)).Unit("crew-99") {
			t.Errorf("%s got an unknown unit in another world", name)
		}
	}
	src.Worlds = func() []World { return []World{{ID: "crew-lab"}, {ID: "fwb", Private: true}} }
	if src.Of(get("/?world=crew-lab", false)).Unit("crew-99") {
		t.Error("an unknown unit showed to an anonymous reader with a private world")
	}
}
