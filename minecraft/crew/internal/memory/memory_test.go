package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path, world string, at time.Time) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return at }
	s.SetWorld(world)
	return s
}

func TestFactsOutliveTheProcessAndStayInTheirWorld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "memory.json")
	at := time.Unix(1000, 0)
	s := open(t, path, "lab", at)
	if err := s.RememberDeath([3]float32{1.5, 64, -2.5}, 0, 7); err != nil {
		t.Fatal(err)
	}
	if err := s.RememberBed(Bed{Stand: [3]int32{4, 64, 5}, Bed: [3]int32{5, 64, 5}}); err != nil {
		t.Fatal(err)
	}

	again := open(t, path, "lab", at.Add(time.Minute))
	d, age, ok := again.RecalledDeath()
	if !ok || d.Pos != [3]float32{1.5, 64, -2.5} || d.Lost != 7 || age != time.Minute {
		t.Errorf("death = %+v, %v, %v", d, age, ok)
	}
	if b, ok := again.RecalledBed(); !ok || b.Stand != [3]int32{4, 64, 5} || b.Bed != [3]int32{5, 64, 5} {
		t.Errorf("bed = %+v, %v", b, ok)
	}

	other := open(t, path, "another", at)
	if _, _, ok := other.RecalledDeath(); ok {
		t.Error("recalled a death from another world")
	}
	if _, ok := other.RecalledBed(); ok {
		t.Error("recalled a bed from another world")
	}

	if err := again.ForgetDeath(); err != nil {
		t.Fatal(err)
	}
	if err := again.ForgetBed(); err != nil {
		t.Fatal(err)
	}
	last := open(t, path, "lab", at)
	if _, _, ok := last.RecalledDeath(); ok {
		t.Error("forgotten death recalled")
	}
	if _, ok := last.RecalledBed(); ok {
		t.Error("forgotten bed recalled")
	}
}

func TestNothingIsKeptBeforeTheWorldIsKnown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.RememberDeath([3]float32{}, 0, 1) == nil {
		t.Error("kept a death of no world")
	}
	if _, _, ok := s.RecalledDeath(); ok {
		t.Error("recalled a death of no world")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("wrote a record: %v", err)
	}
}

func TestForgettingNothingWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	s := open(t, path, "lab", time.Unix(1000, 0))
	if err := s.ForgetDeath(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("wrote a record: %v", err)
	}
}

func TestARecordThatDoesNotParseIsSetAsideAndStartedAfresh(t *testing.T) {
	for name, raw := range map[string]string{"corrupt": "{nonsense", "empty": "", "half right": `{"lab":{"bed":{}},"x":4}`} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "memory.json")
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			s := open(t, path, "lab", time.Unix(1000, 0))
			if b, err := os.ReadFile(s.SetAside()); err != nil || string(b) != raw {
				t.Errorf("set aside = %q, %v", b, err)
			}
			if _, ok := s.RecalledBed(); ok {
				t.Error("recalled a bed out of a record that did not parse")
			}
			if err := s.RememberDeath([3]float32{}, 0, 1); err != nil {
				t.Fatal(err)
			}
			again := open(t, path, "lab", time.Unix(1000, 0))
			if _, _, ok := again.RecalledDeath(); !ok || again.SetAside() != "" {
				t.Errorf("fresh record not kept: %v, aside %q", ok, again.SetAside())
			}
		})
	}
}

func TestARecordThatCannotBeReadIsAnError(t *testing.T) {
	// A directory at the path reads as an error whoever runs the test.
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("opened it")
	}
}

func TestAFailedWriteIsTriedAgainAtTheNextChange(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Set after Open, which would report the file in the way itself.
	s := open(t, filepath.Join(t.TempDir(), "memory.json"), "lab", time.Unix(1000, 0))
	s.path = filepath.Join(dir, "memory.json")
	if s.RememberDeath([3]float32{}, 0, 3) == nil {
		t.Fatal("wrote under a file")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	// Nothing to forget, so only the failed write calls for one.
	if err := s.ForgetBed(); err != nil {
		t.Fatal(err)
	}
	if d, _, ok := open(t, s.path, "lab", time.Unix(1000, 0)).RecalledDeath(); !ok || d.Lost != 3 {
		t.Errorf("death = %+v, %v", d, ok)
	}
}
