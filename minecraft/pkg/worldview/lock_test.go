package worldview

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
)

func TestOpenTakesNoLockOnTheWorld(t *testing.T) {
	for name, open := range map[string]func(string, string) (*leveldb.DB, func(), error){"linked": Open, "still": OpenStill} {
		t.Run(name, func(t *testing.T) {
			dir := world(t, map[string][]byte{"chunk": []byte("v")})
			lock := filepath.Join(dir, "LOCK")
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			_, done, err := open(dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			f, err := os.Open(lock)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Errorf("the world is locked by its reader: %v", err)
			}
		})
	}
}
