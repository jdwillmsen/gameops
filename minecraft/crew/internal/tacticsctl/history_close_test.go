package tacticsctl

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAppendHistoryReportsAFailedClose(t *testing.T) {
	failed := errors.New("close failed")
	closeFile = func(f *os.File) error {
		_ = f.Close()
		return failed
	}
	t.Cleanup(func() { closeFile = (*os.File).Close })

	for _, c := range []struct {
		name string
		// full makes the write itself fail too.
		full bool
	}{
		{"after a good write", false},
		{"after a failed write", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := New(t.TempDir(), "")
			dir := s.stageDir(Lab)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if c.full {
				if _, err := os.Stat("/dev/full"); err != nil {
					t.Skip("no /dev/full")
				}
				if err := os.Symlink("/dev/full", filepath.Join(dir, historyFile)); err != nil {
					t.Fatal(err)
				}
			}
			err := s.appendHistory(Lab, []byte("{}\n"))
			if !errors.Is(err, failed) {
				t.Errorf("err = %v, want the close error", err)
			}
			if c.full && !errors.Is(err, syscall.ENOSPC) {
				t.Errorf("err = %v, want the write error too", err)
			}
		})
	}
}
