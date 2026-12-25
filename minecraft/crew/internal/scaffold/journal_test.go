package scaffold

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path, world string) *Journal {
	t.Helper()
	j, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	j.SetWorld(world)
	return j
}

func TestARecordSurvivesARestartAndIsScopedToItsWorldAndDimension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "unit.json")
	j := open(t, path, "lab")
	for _, y := range []int32{5, 7, 6} {
		if err := j.Add(0, [3]int32{1, y, 2}, "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	again := open(t, path, "lab")
	got := again.Standing(0)
	if len(got) != 3 || got[0].Pos[1] != 7 || got[2].Pos[1] != 5 {
		t.Fatalf("standing = %+v, want three, highest first", got)
	}
	if len(again.Standing(1)) != 0 || len(open(t, path, "other").Standing(0)) != 0 {
		t.Error("blocks were offered for another dimension or world")
	}
	if err := again.Remove(got[0]); err != nil {
		t.Fatal(err)
	}
	if n := len(open(t, path, "lab").Standing(0)); n != 2 {
		t.Errorf("%d left after a removal, want 2", n)
	}
}

func TestTheRecordIsCapped(t *testing.T) {
	j := open(t, filepath.Join(t.TempDir(), "unit.json"), "lab")
	for i := range int32(MaxBlocks) {
		if err := j.Add(0, [3]int32{i, 0, 0}, "netherrack"); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Add(0, [3]int32{-1, 0, 0}, "netherrack"); !errors.Is(err, ErrFull) {
		t.Errorf("err = %v, want ErrFull", err)
	}
}

func TestCleanupsStopBeingDueAfterRepeatedFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unit.json")
	j := open(t, path, "lab")
	if j.Due(0, 0, 0) {
		t.Fatal("an empty record is due")
	}
	if err := j.Add(0, [3]int32{}, "netherrack"); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	j.now = func() time.Time { return clock }
	for range MaxFailures {
		if !j.Due(0, 0, 0) {
			t.Fatal("not due before the failures ran out")
		}
		if err := j.Failed(); err != nil {
			t.Fatal(err)
		}
		if j.Due(0, 0, 0) {
			t.Fatal("due again at once")
		}
		clock = clock.Add(retryAfter)
	}
	if open(t, path, "lab").Due(0, 0, 0) {
		t.Error("still due, and across a restart")
	}
	if err := j.Retry(); err != nil {
		t.Fatal(err)
	}
	if !j.Due(0, 0, 0) {
		t.Error("not due after a retry")
	}
}

func TestAnUnreadableRecordIsAnErrorAndIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unit.json")
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("a broken record opened as empty")
	}
}

func TestTheFailureCountHoldsWhenTheRecordCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	j := open(t, filepath.Join(dir, "sub", "unit.json"), "lab")
	if err := j.Add(0, [3]int32{}, "netherrack"); err != nil {
		t.Fatal(err)
	}
	// A file where the directory was makes every later write fail.
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range MaxFailures {
		if err := j.Failed(); err == nil {
			t.Fatal("the write was expected to fail")
		}
	}
	if !j.GaveUp(0) {
		t.Error("the count was lost with the write")
	}
}
