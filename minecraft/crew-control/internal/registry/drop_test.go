package registry

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var eight = []string{
	"crew-01 Agate", "crew-02 Basalt", "crew-03 Cobble", "crew-04 Dusty",
	"crew-05 Ember", "crew-06 Flint", "crew-07 Gravel", "crew-08 Hazel",
}

// atWork is history holding every one of these units as not retired.
func atWork(units ...string) (out []History) {
	for _, u := range units {
		id, name, _ := strings.Cut(u, " ")
		out = append(out, History{Unit: id, Name: name, At: retiredAt})
	}
	return out
}

func retire(r tomb, units ...string) {
	for _, h := range atWork(units...) {
		h.Retired = true
		r.Record(h)
	}
}

func historyRead(r tomb) bool {
	select {
	case <-r.HistoryRead():
		return true
	default:
		return false
	}
}

func wantServing(t *testing.T, r tomb, units []string, valid, complete bool) {
	t.Helper()
	if got := r.ids(); !slices.Equal(got, units) {
		t.Errorf("serving %v, want %v", got, units)
	}
	if r.Valid() != valid || r.Snapshot().Complete != complete {
		t.Errorf("valid %v complete %v, want %v %v", r.Valid(), r.Snapshot().Complete, valid, complete)
	}
}

func TestReloadRefusesAFileDroppingMoreThanThree(t *testing.T) {
	r := openTomb(t, eight...)
	changes := 0
	r.OnChange(func(*Snapshot) { changes++ })
	r.declare(t, 0, eight[:4]...)
	wantServing(t, r, eight, false, true)
	if changes != 0 {
		t.Errorf("%d changes", changes)
	}
	log := r.logged(t)
	for _, want := range []string{"registry_invalid", "4 units", "crew-05", "crew-08", "last good declaration stays in force"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q: %s", want, log)
		}
	}
	r.Reload()
	if n := strings.Count(r.logged(t), "registry_invalid"); n != 1 {
		t.Errorf("logged %d times", n)
	}
	r.declare(t, 0, eight...)
	wantServing(t, r, eight, true, true)
}

func TestReloadAllowsThreeToLeave(t *testing.T) {
	r := openTomb(t, eight...)
	r.declare(t, 0, eight[:5]...)
	wantServing(t, r, eight[:5], true, true)
}

// A new id is a different unit, so renaming ids drops the old ones.
func TestRenamedIDsCountAsDroppedAndRenamedNamesDoNot(t *testing.T) {
	r := openTomb(t, eight[:4]...)
	r.declare(t, 0, "crew-11 Agate", "crew-12 Basalt", "crew-13 Cobble", "crew-14 Dusty")
	wantServing(t, r, eight[:4], false, true)
	renamed := []string{"crew-01 Jasper", "crew-02 Kettle", "crew-03 Loam", "crew-04 Marble"}
	r.declare(t, 0, renamed...)
	wantServing(t, r, renamed, true, true)
}

func TestASecondBatchWaitsForTheFirstToRetire(t *testing.T) {
	r := openTomb(t, eight...)
	r.Restore(atWork(eight...))
	r.declare(t, 0, eight[:5]...)
	wantServing(t, r, eight[:5], true, true)
	r.declare(t, 0, eight[:2]...)
	wantServing(t, r, eight[:5], false, true)
	retire(r, eight[5:]...)
	r.Reload()
	r.Reload()
	wantServing(t, r, eight[:2], true, true)
}

func TestWithoutHistoryTheFileIsTakenAsIs(t *testing.T) {
	r := openTomb(t, eight[:2]...)
	if historyRead(r) {
		t.Fatal("history read before it was")
	}
	r.Restore(nil)
	if !historyRead(r) {
		t.Fatal("history not read")
	}
	wantServing(t, r, eight[:2], true, true)
}

func TestHistoryLosingMoreThanThreeHoldsEveryUnit(t *testing.T) {
	r := openTomb(t, eight[:4]...)
	changes := 0
	r.OnChange(func(*Snapshot) { changes++ })
	r.Restore(atWork(eight...))
	wantServing(t, r, eight[:4], false, false)
	if changes != 1 || !historyRead(r) {
		t.Errorf("%d changes, history read %v", changes, historyRead(r))
	}
	r.Reload()
	r.Reload()
	wantServing(t, r, eight[:4], false, false)
	log := r.logged(t)
	if n := strings.Count(log, "registry_invalid"); n != 1 || !strings.Contains(log, "no unit is retired") {
		t.Errorf("logged %d times: %s", n, log)
	}
	// Still too few: refused like any other file.
	r.declare(t, 0, append(slices.Clone(eight[:4]), "crew-09 Ingot")...)
	wantServing(t, r, eight[:4], false, false)
	// Declaring the units again is the way out.
	r.declare(t, time.Hour, eight[:5]...)
	wantServing(t, r, eight[:5], true, true)
}

func TestHistoryLosingThreeIsAccepted(t *testing.T) {
	r := openTomb(t, eight[:5]...)
	r.Restore(atWork(eight...))
	wantServing(t, r, eight[:5], true, true)
}

func TestRetiredUnitsDoNotCountAsLeaving(t *testing.T) {
	r := openTomb(t, eight[:2]...)
	history := atWork(eight...)
	for i := 2; i < len(history); i++ {
		history[i].Retired = true
	}
	r.Restore(history)
	wantServing(t, r, eight[:2], true, true)
}

// moveTo rewrites the file with the first n units in a second world.
func moveTo(t *testing.T, r tomb, n int, units ...string) {
	t.Helper()
	body := strings.Replace(tombYAML(units...), "units:\n", "  - {id: other, name: Other, kind: lab}\nunits:\n", 1)
	body = strings.Replace(body, "world: crew-lab", "world: other", n)
	write(t, r.path, body)
	r.Reload()
	r.Reload()
}

func inOther(r tomb) (n int) {
	for _, u := range r.Units() {
		if u.World == "other" {
			n++
		}
	}
	return n
}

// Nothing retires before the history is read, so each batch counts on top of
// the last.
func TestBatchesBeforeTheHistoryIsReadAddUp(t *testing.T) {
	r := openTomb(t, eight...)
	r.declare(t, 0, eight[:5]...)
	wantServing(t, r, eight[:5], true, true)
	r.declare(t, 0, eight[:2]...)
	wantServing(t, r, eight[:5], false, true)
}

func TestHistoryReadAfterABatchCountsWhatWasServed(t *testing.T) {
	r := openTomb(t, eight...)
	r.declare(t, 0, eight[:5]...)
	r.Restore(atWork(eight[0]))
	wantServing(t, r, eight[:5], true, true)
	r = openTomb(t, eight...)
	r.declare(t, 0, eight[:5]...)
	r.Restore(atWork("crew-09 Ingot"))
	wantServing(t, r, eight[:5], false, false)
}

func TestMovingMoreThanThreeUnitsIsRefused(t *testing.T) {
	r := openTomb(t, eight...)
	r.Restore(nil)
	moveTo(t, r, 4, eight...)
	if inOther(r) != 0 || r.Valid() {
		t.Fatalf("%d moved, valid %v", inOther(r), r.Valid())
	}
	moveTo(t, r, 3, eight...)
	if inOther(r) != 3 || !r.Valid() {
		t.Fatalf("%d moved, valid %v", inOther(r), r.Valid())
	}
}

func TestMovesBeforeTheHistoryIsReadAddUp(t *testing.T) {
	r := openTomb(t, eight...)
	moveTo(t, r, 3, eight...)
	moveTo(t, r, 6, eight...)
	if inOther(r) != 3 || r.Valid() {
		t.Fatalf("%d moved, valid %v", inOther(r), r.Valid())
	}
}

// A move fails the unit's work at once, so moves close together count as one.
func TestMovesMadeCloseTogetherAddUp(t *testing.T) {
	r := openTomb(t, eight...)
	r.Restore(atWork(eight...))
	now := retiredAt
	r.now = func() time.Time { return now }
	moveTo(t, r, 3, eight...)
	now = now.Add(MoveWindow - time.Second)
	moveTo(t, r, 6, eight...)
	if inOther(r) != 3 || r.Valid() {
		t.Fatalf("%d moved, valid %v", inOther(r), r.Valid())
	}
	now = now.Add(time.Second)
	r.Reload()
	r.Reload()
	if inOther(r) != 6 || !r.Valid() {
		t.Fatalf("later: %d moved, valid %v", inOther(r), r.Valid())
	}
}

func TestAnEmptyHistoryIsWarnedAbout(t *testing.T) {
	r := openTomb(t, eight...)
	r.Restore(nil)
	if log := r.logged(t); !strings.Contains(log, "registry_unchecked") {
		t.Errorf("log: %s", log)
	}
	r = openTomb(t, eight...)
	r.Restore(atWork(eight...))
	if log := r.logged(t); strings.Contains(log, "registry_unchecked") {
		t.Errorf("log: %s", log)
	}
}
