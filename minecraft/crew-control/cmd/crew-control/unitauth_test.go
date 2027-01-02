package main

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

// Who may call each route with "units" or "squads" in its pattern. One missing
// here fails the test. Only the unit, squad and trainer labels are then tried;
// the operator and public ones are a claim made by hand, and a route a unit
// calls under a path naming neither word is not seen at all.
const (
	byUnit     = "unit"     // the unit comes from the token
	bySquad    = "squad"    // only the unit's own squad
	byTrainer  = "trainer"  // never a unit's token
	byOperator = "operator" // a signed-in operator
	byAnyone   = "public"
)

var unitRoutes = map[string]string{
	"GET /v1/units/{id}/work":         byUnit,
	"POST /v1/units/{id}/events":      byUnit,
	"POST /v1/units/{id}/unit-events": byUnit,
	"POST /v1/units/{id}/hello":       byUnit,
	"POST /v1/units/{id}/phase":       byUnit,
	"POST /v1/units/{id}/chest/begin": byUnit,
	"POST /v1/units/{id}/chest/end":   byUnit,
	"POST /v1/units/{id}/chest/keep":  byUnit,
	"POST /v1/squads/{id}/hello":      byUnit,
	"POST /v1/squads/{id}/status":     byUnit,
	"POST /v1/squads/{id}/callout":    byUnit,
	"GET /v1/squads/{id}/orders":      bySquad,
	"GET /v1/squads/{id}/profile":     bySquad,
	"GET /v1/squads/{id}/duel":        bySquad,
	"PUT /v1/squads/{id}/profile":     byTrainer,
	"PUT /v1/squads/{id}/duel":        byTrainer,

	"POST /v1/units/{id}/drain":                   byOperator,
	"POST /v1/units/{id}/undrain":                 byOperator,
	"POST /v1/units/{id}/unpark":                  byOperator,
	"POST /v1/units/{id}/retry":                   byOperator,
	"POST /v1/units/{id}/offboard/abandon-return": byOperator,

	"GET /v1/units/{id}/drain":             byOperator,
	"POST /v1/squads/{id}/order":           byOperator,
	"POST /v1/squads/{id}/start":           byOperator,
	"GET /v1/squads":                       byAnyone,
	"GET /v1/squads/stream":                byAnyone,
	"GET /v1/squads/{id}":                  byAnyone,
	"GET /v1/units":                        byAnyone,
	"GET /v1/units/stream":                 byAnyone,
	"GET /v1/units/{id}/lifecycle":         byAnyone,
	"GET /v1/units/{id}/explain":           byOperator,
	"GET /v1/units/{id}/inventory/changes": byOperator,

	// The read-only camera proxy to the units' own pages.
	"/units/{id}/camera":     byAnyone,
	"/units/{id}/v1/state":   byAnyone,
	"/units/{id}/v1/camera/": byAnyone,
}

func TestEveryUnitRouteIsClassified(t *testing.T) {
	// A pattern written out with a method, or handed to a mux without one.
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`"((?:GET|POST|PUT|DELETE|PATCH) /[^" ]*(?:units|squads)[^" ]*)"`),
		regexp.MustCompile(`Handle(?:Func|Unit)?\(\s*"([^"]*(?:units|squads)[^"]*)"`),
	}
	found := map[string]bool{}
	for _, root := range []string{"../..", "../../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "node_modules" {
				return fs.SkipDir
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, pattern := range patterns {
				for _, m := range pattern.FindAllStringSubmatch(string(src), -1) {
					found[m[1]] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for p := range found {
		if unitRoutes[p] == "" {
			t.Errorf("%s is not classified: a route a unit calls must take the unit from its token", p)
		}
	}
	for p := range unitRoutes {
		if !found[p] {
			t.Errorf("%s is classified but no longer mounted", p)
		}
	}
}

var (
	currentKey  = strings.Repeat("a", 64)
	previousKey = strings.Repeat("b", 64)
	secondKey   = strings.Repeat("c", 64)
)

const testRegistry = `
worlds:
  - {id: crew-lab, name: Lab, kind: lab, level: crew-lab, server: {host: mc, port: 19132}, visibility: public}
  - {id: second-lab, name: Second, kind: lab, level: second, server: {host: mc2, port: 19132}, visibility: public}
units:
  - {id: crew-01, name: Agate, world: crew-lab, url: "http://crew-01:8080", role: warrior, squad: lab-alpha}
  - {id: crew-02, name: Basalt, world: crew-lab, url: "http://crew-02:8080", role: warrior, squad: lab-bravo}
  - {id: crew-03, name: Cobble, world: second-lab, url: "http://crew-03:8080", role: warrior, squad: lab-charlie}
  - {id: crew-04, name: Dusty, world: crew-lab, url: "http://crew-04:8080", role: warrior, squad: lab-mixed}
  - {id: crew-05, name: Ember, world: second-lab, url: "http://crew-05:8080", role: warrior, squad: lab-mixed}
`

type unitServer struct {
	mux  *http.ServeMux
	logs func() string
}

func newUnitServer(t *testing.T, shared string, keyFiles map[string]string) unitServer {
	t.Helper()
	snap, err := registry.Parse([]byte(testRegistry))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, key := range keyFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The logger keeps the streams it was built with, so a file stands in for
	// them while it is built.
	out, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = out.Close() })
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, out
	log := logging.New("info")
	os.Stdout, os.Stderr = stdout, stderr
	// Configured and mounted as main does it.
	t.Setenv("WORK_TOKEN", shared)
	t.Setenv("UNIT_KEYS_DIR", dir)
	auth := unitAuthFromEnv(snap.Roster, log)
	mux := http.NewServeMux()
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), snap.Roster, auth, nil)
	tracker := lifecycle.New(func(lifecycle.Change) {})
	(&lifecycle.UnitAPI{Tracker: tracker, Declared: func(id string) (lifecycle.Declaration, bool) {
		return declarationOf(snap, id)
	}}).Mount(api)
	mountClaims(api, &claimStore{}, snap.Roster, tracker, log)
	return unitServer{mux, func() string {
		raw, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}}
}

func (s unitServer) call(route, unit, squadID, body, token string) (int, string) {
	method, path, _ := strings.Cut(route, " ")
	id := unit
	if strings.Contains(path, "/squads/") {
		id = squadID
	}
	path = strings.Replace(path, "{id}", id, 1)
	if strings.HasSuffix(path, "/work") {
		path += "?wait=1s"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	var out map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out["reason_code"]
}

func bodyFor(route, unit string) string {
	switch route {
	case "POST /v1/squads/{id}/hello":
		return `{"unit":"` + unit + `","role":"vanguard"}`
	case "POST /v1/squads/{id}/status":
		return `{"unit":"` + unit + `","hp":20,"food":20,"weapon":"","pos":{"x":0,"y":0,"z":0}}`
	case "POST /v1/squads/{id}/callout":
		return `{"unit":"` + unit + `","kind":"need_heal"}`
	}
	return `{}`
}

func inSquadBody(route string) bool {
	return strings.HasPrefix(route, "POST /v1/squads/")
}

// admitted reports an answer from the handler, past the token check.
func admitted(status int) bool {
	return status != http.StatusUnauthorized && status != http.StatusForbidden
}

func TestUnitRoutesBindTheUnitToItsToken(t *testing.T) {
	s := newUnitServer(t, "shared-token", map[string]string{
		"crew-lab": currentKey, "crew-lab.previous": previousKey, "second-lab": secondKey,
	})
	own := unitauth.Token(currentKey, "crew-lab", "crew-01")
	rotating := unitauth.Token(previousKey, "crew-lab", "crew-01")
	trainer := unitauth.Token(currentKey, "crew-lab", unitauth.Trainer)
	wrongWorld := unitauth.Token(secondKey, "second-lab", "crew-01")
	otherTrainer := unitauth.Token(secondKey, "second-lab", unitauth.Trainer)

	for route, who := range unitRoutes {
		if who == byOperator || who == byAnyone {
			continue
		}
		body := bodyFor(route, "crew-01")
		expect := func(name, unit, squadID, body, token string, status int, code string) {
			t.Helper()
			got, gotCode := s.call(route, unit, squadID, body, token)
			if status == 0 && !admitted(got) || status != 0 && (got != status || gotCode != code) {
				t.Errorf("%s, %s: got %d %q", route, name, got, gotCode)
			}
		}
		expect("no token", "crew-01", "lab-alpha", body, "", 401, unitauth.CodeRejected)
		expect("wrong world", "crew-01", "lab-alpha", body, wrongWorld, 403, unitauth.CodeWorldMismatch)
		expect("shared token", "crew-01", "lab-alpha", body, "shared-token", 0, "")
		if who == byTrainer {
			expect("unit token", "crew-01", "lab-alpha", body, own, 403, unitauth.CodeNotAllowed)
			expect("trainer", "crew-01", "lab-alpha", body, trainer, 0, "")
			expect("another world's trainer", "crew-01", "lab-alpha", body, otherTrainer, 403, unitauth.CodeWorldMismatch)
			continue
		}
		expect("own token", "crew-01", "lab-alpha", body, own, 0, "")
		expect("key being rotated out", "crew-01", "lab-alpha", body, rotating, 0, "")
		if who == bySquad {
			expect("another squad", "crew-01", "lab-bravo", body, own, 403, unitauth.CodeSquadMismatch)
			expect("trainer", "crew-01", "lab-bravo", body, trainer, 0, "")
			expect("another world's trainer", "crew-01", "lab-alpha", body, otherTrainer, 403, unitauth.CodeWorldMismatch)
			continue
		}
		expect("trainer", "crew-01", "lab-alpha", body, trainer, 403, unitauth.CodeNotAllowed)
		if inSquadBody(route) {
			expect("another unit in body", "", "lab-alpha", bodyFor(route, "crew-02"), own, 403, unitauth.CodeUnitMismatch)
			expect("unknown unit in body", "", "lab-alpha", bodyFor(route, "crew-09"), own, 403, unitauth.CodeUnitMismatch)
			expect("another squad", "", "lab-bravo", body, own, 403, unitauth.CodeSquadMismatch)
		} else {
			expect("another unit in path", "crew-02", "", body, own, 403, unitauth.CodeUnitMismatch)
			expect("unknown unit in path", "crew-09", "", body, own, 403, unitauth.CodeUnitMismatch)
		}
	}
}

// The unit is the token's, so a squad report need not name it.
func TestSquadReportTakesTheUnitFromTheToken(t *testing.T) {
	s := newUnitServer(t, "", map[string]string{"crew-lab": currentKey})
	own := unitauth.Token(currentKey, "crew-lab", "crew-01")
	if got, code := s.call("POST /v1/squads/{id}/hello", "", "lab-alpha", `{"role":"vanguard"}`, own); got != http.StatusNoContent {
		t.Fatalf("hello = %d %q", got, code)
	}
	if got, code := s.call("POST /v1/squads/{id}/callout", "", "lab-alpha", `{"kind":"need_heal"}`, own); got != http.StatusNoContent {
		t.Fatalf("callout = %d %q", got, code)
	}
}

// A squad with units in two worlds belongs to neither world's trainer.
func TestNoTrainerForASquadAcrossWorlds(t *testing.T) {
	s := newUnitServer(t, "", map[string]string{"crew-lab": currentKey, "second-lab": secondKey})
	for world, key := range map[string]string{"crew-lab": currentKey, "second-lab": secondKey} {
		trainer := unitauth.Token(key, world, unitauth.Trainer)
		if got, code := s.call("GET /v1/squads/{id}/profile", "", "lab-mixed", "", trainer); got != 403 || code != unitauth.CodeWorldMismatch {
			t.Errorf("%s trainer: got %d %q", world, got, code)
		}
	}
}

func TestTokenWindows(t *testing.T) {
	const route = "GET /v1/units/{id}/work"
	old := unitauth.Token(previousKey, "crew-lab", "crew-01")
	fresh := unitauth.Token(currentKey, "crew-lab", "crew-01")
	for name, tc := range map[string]struct {
		shared string
		keys   map[string]string
		ok     []string
		no     []string
	}{
		"before any key":     {"shared-token", nil, []string{"shared-token"}, []string{fresh}},
		"both kinds":         {"shared-token", map[string]string{"crew-lab": previousKey}, []string{"shared-token", old}, []string{fresh}},
		"rotating":           {"shared-token", map[string]string{"crew-lab": currentKey, "crew-lab.previous": previousKey}, []string{"shared-token", old, fresh}, nil},
		"rotation finished":  {"shared-token", map[string]string{"crew-lab": currentKey}, []string{fresh}, []string{old}},
		"shared one removed": {"", map[string]string{"crew-lab": currentKey}, []string{fresh}, []string{"shared-token"}},
	} {
		s := newUnitServer(t, tc.shared, tc.keys)
		for i, token := range tc.ok {
			if got, _ := s.call(route, "crew-01", "", "", token); !admitted(got) {
				t.Errorf("%s: accepted token %d got %d", name, i, got)
			}
		}
		for i, token := range tc.no {
			if got, _ := s.call(route, "crew-01", "", "", token); got != http.StatusUnauthorized {
				t.Errorf("%s: refused token %d got %d", name, i, got)
			}
		}
	}
}

func TestUnitTokenKindIsLoggedWithoutTheToken(t *testing.T) {
	s := newUnitServer(t, "shared-token", map[string]string{"crew-lab": currentKey})
	own := unitauth.Token(currentKey, "crew-lab", "crew-01")
	const route = "POST /v1/units/{id}/unit-events"
	for _, token := range []string{"shared-token", "shared-token", own, own} {
		s.call(route, "crew-01", "", "{}", token)
	}
	out := s.logs()
	if n := strings.Count(out, "unit_token_kind"); n != 2 {
		t.Errorf("logged %d times, want one per change:\n%s", n, out)
	}
	for _, secret := range []string{"shared-token", currentKey, own[strings.LastIndex(own, ".")+1:]} {
		if strings.Contains(out, secret) {
			t.Error("a token or key is in the log")
		}
	}
}
