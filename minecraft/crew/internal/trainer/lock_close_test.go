//go:build unix

package trainer

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

func failClose(t *testing.T) error {
	t.Helper()
	failed := errors.New("close failed")
	closeFile = func(f *os.File) error {
		_ = f.Close()
		return failed
	}
	t.Cleanup(func() { closeFile = (*os.File).Close })
	return failed
}

// The PID is written through this handle, so a failed close can mean it was
// lost, and release has no error to return.
func TestReleaseReportsAFailedClose(t *testing.T) {
	s := newStore(t)
	release, err := s.Lock(tactics.FamilyZombie)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(prev) })
	failClose(t)
	release()
	if !strings.Contains(out.String(), "close failed") {
		t.Errorf("log = %q, want the close error", out.String())
	}
}

func TestARefusedLockKeepsBothErrors(t *testing.T) {
	s := newStore(t)
	release, err := s.Lock(tactics.FamilyZombie)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	failed := failClose(t)
	_, err = s.Lock(tactics.FamilyZombie)
	if !errors.Is(err, ErrLocked) || !errors.Is(err, failed) {
		t.Errorf("err = %v, want ErrLocked and the close error", err)
	}
}
