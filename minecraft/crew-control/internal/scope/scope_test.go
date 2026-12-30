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
