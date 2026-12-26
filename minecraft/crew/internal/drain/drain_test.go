package drain

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAUnitNeverDrainedWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drain", "crew-01")
	s := Open(path, func(err error) { t.Error(err) })
	s.Apply(Off)
	s.Apply("")
	s.Apply("unknown")
	if s.Draining() || s.Parked() || s.Phase() != "" {
		t.Fatalf("phase = %q", s.Phase())
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("a record was made: %v", err)
	}
}

func TestWhatTheControllerSaidOutlivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crew-01")
	fail := func(err error) { t.Error(err) }
	s := Open(path, fail)
	s.Apply(Drain)
	s.Apply(Drain)
	if s = Open(path, fail); s.Phase() != PhaseDraining || s.Parked() {
		t.Fatalf("after a restart: %q", s.Phase())
	}
	s.Apply(Leave)
	if s = Open(path, fail); s.Phase() != PhaseParked || !s.Draining() {
		t.Fatalf("after a restart: %q", s.Phase())
	}
	// A controller still reading its records must not unpark anyone.
	s.Apply("unknown")
	if !s.Parked() {
		t.Fatal("an unrecognised value unparked the unit")
	}
	s.Apply(Off)
	if s = Open(path, fail); s.Draining() {
		t.Fatalf("still %q", s.Phase())
	}
}

func TestParkingEndsTheSessionAndHoldsTheNextOne(t *testing.T) {
	s := Open("", nil)
	s.Apply(Drain)
	sess, release, err := s.Admit(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if sess.Err() != nil {
		t.Fatal("a draining unit lost its session")
	}
	s.Apply(Leave)
	select {
	case <-sess.Done():
	case <-time.After(time.Second):
		t.Fatal("parking did not end the session")
	}

	admitted := make(chan struct{})
	go func() {
		if _, cancel, err := s.Admit(context.Background()); err == nil {
			cancel()
			close(admitted)
		}
	}()
	select {
	case <-admitted:
		t.Fatal("a parked unit was let back in")
	case <-time.After(50 * time.Millisecond):
	}
	s.Apply(Off)
	select {
	case <-admitted:
	case <-time.After(time.Second):
		t.Fatal("a unit taken back into service stayed out")
	}
}
