package registry

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
)

func tombYAML(units ...string) string {
	out := "worlds:\n  - {id: crew-lab, name: Crew lab, kind: lab}\nunits:\n"
	for _, u := range units {
		id, name, _ := strings.Cut(u, " ")
		out += "  - {id: " + id + ", name: " + name + ", world: crew-lab, url: \"http://" + id + ":8080\"}\n"
	}
	return out
}

var fleet = []string{"crew-01 Agate", "crew-02 Basalt", "crew-03 Opal"}

var retiredAt = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

type tomb struct {
	*Registry
	path, errs string
}

// logged is what the registry has written to stdout and stderr.
func (r tomb) logged(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(r.errs)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func openTomb(t *testing.T, units ...string) tomb {
	t.Helper()
	path, errs := filepath.Join(t.TempDir(), "registry.yaml"), filepath.Join(t.TempDir(), "stderr")
	write(t, path, tombYAML(units...))
	f, err := os.Create(errs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	// The logger takes the stream it finds when it is made.
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	log := logging.New("info")
	os.Stdout, os.Stderr = stdout, stderr
	r, err := Open(path, "", log)
	if err != nil {
		t.Fatal(err)
	}
	return tomb{r, path, errs}
}

// declare rewrites the file and reads it often enough for the change to apply.
func (r tomb) declare(t *testing.T, after time.Duration, units ...string) {
	t.Helper()
	r.now = func() time.Time { return retiredAt.Add(after) }
	write(t, r.path, tombYAML(units...))
	r.Reload()
	r.Reload()
}

func (r tomb) ids() (out []string) {
	for _, u := range r.Units() {
		out = append(out, u.ID+" "+u.Name)
	}
	return out
}

// removed is a fleet whose third unit was dropped and then retired.
func removed(t *testing.T) tomb {
	t.Helper()
	r := openTomb(t, fleet...)
	r.declare(t, 0, fleet[:2]...)
	r.Record(History{Unit: "crew-03", Name: "Opal", Retired: true, At: retiredAt})
	return r
}

func TestARollbackInsideTheWindowIsAnUndo(t *testing.T) {
	for name, after := range map[string]time.Duration{
		"two minutes later":           2 * time.Minute,
		"just inside the window":      UndoWindow - time.Second,
		"the clock has stepped back":  -time.Hour,
		"the clock went back past it": -48 * time.Hour,
	} {
		r := removed(t)
		r.declare(t, after, fleet...)
		if got := r.ids(); !slices.Equal(got, fleet) || !r.Valid() {
			t.Errorf("%s: units %v, valid %v", name, got, r.Valid())
		}
	}
}

// Only the refused unit is left out: the rest of the same change applies.
func TestARollbackAfterTheWindowRefusesThatUnitAlone(t *testing.T) {
	r := removed(t)
	want := []string{"crew-01 Agate", "crew-02 Basalt", "crew-04 Jasper"}
	r.declare(t, 25*time.Hour, append(slices.Clone(fleet), "crew-04 Jasper")...)
	if got := r.ids(); !slices.Equal(got, want) || r.Valid() {
		t.Fatalf("units %v, valid %v", got, r.Valid())
	}
	r.Reload()
	log := r.logged(t)
	if n := strings.Count(log, "registry_invalid"); n != 1 {
		t.Fatalf("logged %d times: %s", n, log)
	}
	for _, s := range []string{`"units":["crew-03"]`, "unit crew-03 was retired at 2026-01-10T12:00:00Z", "remove it"} {
		if !strings.Contains(log, s) {
			t.Errorf("log lacks %q: %s", s, log)
		}
	}
	r.declare(t, 25*time.Hour, want...)
	if !r.Valid() {
		t.Fatal("still invalid once the unit is gone from the file")
	}
}

func TestARetiredIDOrNameIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		add, why string
	}{
		"the id under another name": {"crew-03 Jasper", `was retired as \"Opal\"`},
		"the name on another id":    {"crew-04 opal", "belongs to retired unit crew-03"},
	} {
		r := removed(t)
		r.declare(t, 2*time.Minute, append(slices.Clone(fleet[:2]), c.add)...)
		if got := r.ids(); !slices.Equal(got, fleet[:2]) {
			t.Errorf("%s: units %v", name, got)
		}
		if log := r.logged(t); !strings.Contains(log, c.why) {
			t.Errorf("%s: log %s", name, log)
		}
	}
}

// A record gone wrong must not stop a unit that is at work.
func TestAUnitInServiceIsNeverPutOut(t *testing.T) {
	r := openTomb(t, fleet...)
	r.Record(History{Unit: "crew-03", Name: "Opal", Retired: true, At: retiredAt})
	r.Record(History{Unit: "crew-09", Name: "Basalt", Retired: true, At: retiredAt})
	r.declare(t, 25*time.Hour, append(slices.Clone(fleet), "crew-04 Jasper")...)
	if got := r.ids(); len(got) != 4 || !r.Valid() {
		t.Fatalf("units %v, valid %v", got, r.Valid())
	}
}

func TestARenameToARetiredNameKeepsTheOldOne(t *testing.T) {
	r := removed(t)
	r.declare(t, time.Minute, "crew-01 Opal", "crew-02 Basalt")
	if got := r.ids(); !slices.Equal(got, fleet[:2]) || r.Valid() {
		t.Fatalf("units %v, valid %v", got, r.Valid())
	}
}

// Until the history can be read, a database being slow or away, every declared
// unit is served.
func TestColdStartServesEveryUnitUntilHistoryArrives(t *testing.T) {
	r := openTomb(t, fleet...)
	r.now = func() time.Time { return retiredAt.Add(25 * time.Hour) }
	if got := r.ids(); !slices.Equal(got, fleet) {
		t.Fatalf("units %v", got)
	}
	var changed []*Snapshot
	r.OnChange(func(s *Snapshot) { changed = append(changed, s) })
	r.Restore([]History{
		{Unit: "crew-03", Name: "Opal", Retired: true, At: retiredAt},
		{Unit: "crew-01", Name: "Agate", At: retiredAt},
	})
	if got := r.ids(); !slices.Equal(got, fleet[:2]) || r.Valid() || len(changed) != 1 {
		t.Fatalf("units %v, valid %v, changes %d", got, r.Valid(), len(changed))
	}
	r.Reload()
	r.Reload()
	if got := r.ids(); !slices.Equal(got, fleet[:2]) || len(changed) != 1 {
		t.Fatalf("after reload: units %v, changes %d", got, len(changed))
	}
}

// A name once retired, then given to a unit that has worked under it, is that
// unit's.
func TestColdStartKeepsAUnitWithItsOwnHistory(t *testing.T) {
	r := openTomb(t, fleet...)
	r.Restore([]History{
		{Unit: "crew-09", Name: "Opal", Retired: true, At: retiredAt},
		{Unit: "crew-03", Name: "Opal", At: retiredAt},
	})
	if got := r.ids(); !slices.Equal(got, fleet) || !r.Valid() {
		t.Fatalf("units %v", got)
	}
}

func TestHistoryThatRefusesEveryUnitEmptiesNothing(t *testing.T) {
	var all []History
	for _, u := range fleet {
		id, name, _ := strings.Cut(u, " ")
		all = append(all, History{Unit: id, Name: name, Retired: true, At: retiredAt})
	}
	r := openTomb(t, fleet...)
	r.now = func() time.Time { return retiredAt.Add(25 * time.Hour) }
	r.Restore(all)
	if got := r.ids(); !slices.Equal(got, fleet) || r.Valid() {
		t.Fatalf("cold start: units %v, valid %v", got, r.Valid())
	}

	r = openTomb(t, "crew-04 Jasper")
	for _, h := range all {
		r.Record(h)
	}
	r.declare(t, 25*time.Hour, fleet...)
	if got := r.ids(); !slices.Equal(got, []string{"crew-04 Jasper"}) || r.Valid() {
		t.Fatalf("reload: units %v, valid %v", got, r.Valid())
	}
}

// A rename refused while serving is still in the file after a restart, and the
// unit's history has it under the name it kept.
func TestColdStartKeepsARenamedUnitUnderItsRecordedName(t *testing.T) {
	r := openTomb(t, "crew-01 Agate", "crew-02 Opal")
	r.Restore([]History{
		{Unit: "crew-09", Name: "Opal", Retired: true, At: retiredAt},
		{Unit: "crew-02", Name: "Basalt", At: retiredAt},
	})
	want := []string{"crew-01 Agate", "crew-02 Basalt"}
	if got := r.ids(); !slices.Equal(got, want) || r.Valid() {
		t.Fatalf("units %v, valid %v", got, r.Valid())
	}
	r.Reload()
	if got := r.ids(); !slices.Equal(got, want) || r.Valid() {
		t.Fatalf("after reload: units %v, valid %v", got, r.Valid())
	}
}

func TestHistoryRefusingEveryUnitStaysReported(t *testing.T) {
	r := openTomb(t, fleet[:1]...)
	r.now = func() time.Time { return retiredAt.Add(25 * time.Hour) }
	r.Restore([]History{{Unit: "crew-01", Name: "Agate", Retired: true, At: retiredAt}})
	r.Reload()
	r.Reload()
	if got := r.ids(); !slices.Equal(got, fleet[:1]) || r.Valid() {
		t.Fatalf("units %v, valid %v", got, r.Valid())
	}
	r.declare(t, 25*time.Hour, "crew-04 Jasper")
	if !r.Valid() {
		t.Fatal("still invalid once the unit is gone")
	}
}
