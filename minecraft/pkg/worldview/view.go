// Package worldview opens a Bedrock world's LevelDB for a reader. The open
// runs on links under a work directory, because even a read-only open
// creates a LOCK file and the world being read must be left exactly as the
// server wrote it.
package worldview

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
)

// Open opens the LevelDB at dbDir read-only, for a reader that goes over
// its records, and returns what closes it again. The reader sees every write
// in the world's logs that the server would replay; a log damaged anywhere
// but at the end of the newest one fails the open.
//
// workDir belongs to one reader: a view left there by a run that was killed
// is removed on the next open, which would pull the files out from under a
// second reader sharing the directory.
func Open(dbDir, workDir string) (*leveldb.DB, func(), error) {
	return open(dbDir, workDir, linkOrCopy)
}

// OpenStill is Open for a world nothing is writing, such as an unpacked
// backup. The view points at the world's files instead of holding them, so it
// costs no copy where workDir is on another filesystem.
func OpenStill(dbDir, workDir string) (*leveldb.DB, func(), error) {
	return open(dbDir, workDir, symlink)
}

func open(dbDir, workDir string, place func(src, dst string) error) (*leveldb.DB, func(), error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, nil, err
	}
	if stale, err := filepath.Glob(filepath.Join(workDir, "view-*")); err == nil {
		for _, dir := range stale {
			_ = os.RemoveAll(dir)
		}
	}
	view, err := os.MkdirTemp(workDir, "view-")
	if err != nil {
		return nil, nil, err
	}
	db, err := openView(dbDir, view, place)
	if err != nil {
		_ = os.RemoveAll(view)
		return nil, nil, fmt.Errorf("open world: %w", err)
	}
	return db, func() {
		_ = db.Close()
		_ = os.RemoveAll(view)
	}, nil
}

func openView(dbDir, view string, place func(src, dst string) error) (*leveldb.DB, error) {
	entries, err := os.ReadDir(dbDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		// The view makes its own LOCK: through a link, locking it would lock
		// the world's.
		if !e.Type().IsRegular() || e.Name() == "LOCK" || strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		if err := place(filepath.Join(dbDir, e.Name()), filepath.Join(view, e.Name())); err != nil {
			return nil, err
		}
	}
	if err := replayLogs(dbDir, view); err != nil {
		return nil, err
	}
	return leveldb.OpenFile(view, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
}

func symlink(src, dst string) error {
	abs, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	return os.Symlink(abs, dst)
}

// linkOrCopy falls back to copying where a link cannot be made, such as
// across filesystems.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
