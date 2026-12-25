package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

const good = `
worlds:
  - id: crew-lab
    name: Crew lab
    kind: lab
    server: {host: bedrock.internal, port: 31136}
    level: crew-lab
    places:
      - {id: store, name: Store, kind: chest, box: {min: {x: 1, y: 2, z: 3}, max: {x: 1, y: 2, z: 3}}}
    return_place: store
units:
  - {id: crew-01, name: Agate, world: crew-lab, role: miner, url: "http://crew-01:8080"}
  - {id: crew-02, name: Basalt, world: crew-lab, role: warrior, squad: lab-alpha, squad_role: striker, url: "http://crew-02:8080", retire: true}
`

const one = `[{"id":"crew-09","name":"Iron","url":"http://crew-09:8080"}]`

func TestParseReadsTheDeclaration(t *testing.T) {
	s, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	w, ok := s.World("crew-lab")
	if !ok || w.ReturnPlace != "store" || len(w.Places) != 1 || w.Visibility != VisibilityPublic {
		t.Fatalf("world = %+v", w)
	}
	u, ok := s.Roster.Get("crew-02")
	if !ok || u.Squad != "lab-alpha" || u.SquadRole != "striker" || !u.Retire || u.World != "crew-lab" {
		t.Fatalf("unit = %+v", u)
	}
}

func TestParseRefusesTheWholeFile(t *testing.T) {
	swap := func(a, b string) string { return strings.Replace(good, a, b, 1) }
	cases := map[string]string{
		"empty":                "",
		"not yaml":             "worlds: [",
		"two documents":        good + "\n---\n" + good,
		"no worlds":            "units: []",
		"no units":             good[:strings.Index(good, "units:")] + "units: []",
		"units key missing":    good[:strings.Index(good, "units:")],
		"fwb id":               strings.ReplaceAll(good, "crew-lab", "fwb"),
		"fwb in id":            strings.ReplaceAll(good, "crew-lab", "my-fwb"),
		"fwb name":             swap("name: Crew lab", "name: FWB"),
		"fwb level":            swap("level: crew-lab", "level: Fwb"),
		"fwb server":           swap("bedrock.internal", "minecraft-fwb.internal"),
		"fwb unit url":         swap("http://crew-01:8080", "http://crew.minecraft-fwb.svc:8080"),
		"unknown key":          swap("retire: true", "retier: true"),
		"duplicate id":         swap("id: crew-02", "id: crew-01"),
		"duplicate name":       swap("name: Basalt", "name: agate"),
		"fwb":                  swap("kind: lab", "kind: fwb"),
		"other kind":           swap("kind: lab", "kind: creative"),
		"short world id":       strings.ReplaceAll(good, "crew-lab", "x"),
		"undeclared world":     swap("world: crew-lab, role: miner", "world: other, role: miner"),
		"no world":             swap("world: crew-lab, role: miner", "role: miner"),
		"no url":               swap(`, url: "http://crew-01:8080"`, ""),
		"bad role":             swap("role: miner", "role: Miner!"),
		"unknown return place": swap("return_place: store", "return_place: shed"),
		"bad visibility":       swap("return_place: store", "visibility: private"),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(raw)); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReloadKeepsTheLastGoodFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	write(t, path, good)
	r, err := Open(path, "", logging.New("error"))
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	r.OnChange(func(*Snapshot) { changes++ })

	write(t, path, strings.Replace(good, "kind: lab", "kind: fwb", 1))
	r.Reload()
	r.Reload()
	if r.Valid() || !r.Has("crew-01") || changes != 0 {
		t.Fatalf("valid=%v has=%v changes=%d", r.Valid(), r.Has("crew-01"), changes)
	}

	write(t, path, good+`  - {id: crew-03, name: Coal, world: crew-lab, url: "http://crew-03:8080"}`+"\n")
	r.Reload()
	r.Reload()
	if !r.Valid() || !r.Has("crew-03") || changes != 1 {
		t.Fatalf("valid=%v has=%v changes=%d", r.Valid(), r.Has("crew-03"), changes)
	}
}

func TestOpenFallsBackToUnits(t *testing.T) {
	log := logging.New("error")
	r, err := Open("", one, log)
	if err != nil {
		t.Fatal(err)
	}
	w, ok := r.Snapshot().World("crew-lab")
	u, _ := r.Get("crew-09")
	if !ok || w.Name != "Crew lab" || u.World != "crew-lab" {
		t.Fatalf("world=%+v unit=%+v", w, u)
	}

	missing := filepath.Join(t.TempDir(), "absent.yaml")
	r, err = Open(missing, one, log)
	if err != nil {
		t.Fatal(err)
	}
	if r.Valid() || !r.Has("crew-09") {
		t.Fatalf("valid=%v has=%v", r.Valid(), r.Has("crew-09"))
	}
	write(t, missing, good)
	r.Reload()
	r.Reload()
	if !r.Valid() || !r.Has("crew-01") || r.Has("crew-09") {
		t.Fatal("the file did not take over once it was good")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "absent.yaml"), "", log); err == nil {
		t.Error("no file and no units should not start")
	}
}

func TestReloadWaitsForASecondRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	write(t, path, good)
	r, err := Open(path, "", logging.New("error"))
	if err != nil {
		t.Fatal(err)
	}
	// Cut at a unit boundary, as a half-written file can be: it parses.
	write(t, path, good[:strings.Index(good, "  - {id: crew-02")])
	r.Reload()
	if !r.Has("crew-02") {
		t.Fatal("one read of a short file dropped a unit")
	}
	write(t, path, good)
	r.Reload()
	write(t, path, good[:strings.Index(good, "  - {id: crew-02")])
	r.Reload()
	if !r.Has("crew-02") {
		t.Fatal("two reads that were not in a row counted as agreeing")
	}
	r.Reload()
	if r.Has("crew-02") {
		t.Fatal("a change read twice was not adopted")
	}
}

func TestUnitsValueRefusesAnFWBAddress(t *testing.T) {
	raw := `[{"id":"crew-09","name":"Iron","url":"http://crew.minecraft-fwb.svc:8080"}]`
	if _, err := Open("", raw, logging.New("error")); err == nil {
		t.Error("CREW_UNITS put a unit on fwb")
	}
}

func TestUnitsValueRefusesFWB(t *testing.T) {
	raw := `[{"id":"crew-09","name":"Iron","url":"http://crew-09:8080","world":"fwb"}]`
	if _, err := Open("", raw, logging.New("error")); err == nil {
		t.Error("CREW_UNITS put a unit on fwb")
	}
}

func TestWorldsHideWhatIsNotPublic(t *testing.T) {
	raw := strings.Replace(good, "units:", `  - {id: hidden-lab, name: Hidden, kind: lab, visibility: operators}
units:`, 1)
	path := filepath.Join(t.TempDir(), "registry.yaml")
	write(t, path, raw)
	r, err := Open(path, "", logging.New("error"))
	if err != nil {
		t.Fatal(err)
	}
	signedIn := false
	mux := http.NewServeMux()
	r.MountWorlds(mux, func(*http.Request) bool { return signedIn }, func() map[string]bool { return map[string]bool{"crew-01": true} })
	get := func() (string, []worldView) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/worlds", nil))
		var out []worldView
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return rec.Body.String(), out
	}
	body, out := get()
	if len(out) != 1 || out[0].Units != (unitCounts{Total: 2, Online: 1}) {
		t.Fatalf("anonymous = %s", body)
	}
	if strings.Contains(body, "bedrock.internal") || strings.Contains(body, "31136") || strings.Contains(body, "store") {
		t.Errorf("the public list carries what it must not: %s", body)
	}
	signedIn = true
	if _, out = get(); len(out) != 2 {
		t.Errorf("signed in sees %d worlds", len(out))
	}
}

func TestStoppedIsOptionalPerUnit(t *testing.T) {
	const older = `worlds: [{id: crew-lab, name: Crew lab, kind: lab}]
units:
  - {id: crew-01, name: Agate, world: crew-lab, url: "http://crew-01:8080"}
`
	for body, want := range map[string]bool{older: false, older[:len(older)-2] + ", stopped: true}\n": true} {
		snap, err := Parse([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if u, _ := snap.Roster.Get("crew-01"); u.Stopped != want {
			t.Errorf("stopped = %v, want %v", u.Stopped, want)
		}
	}
}
