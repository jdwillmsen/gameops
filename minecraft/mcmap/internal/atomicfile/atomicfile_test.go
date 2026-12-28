package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWrite_LeavesTheWholeFileAndNoLitter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "made")
	path := filepath.Join(dir, "f.json")
	for _, body := range []string{"first", "second, longer than the first"} {
		if err := Write(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != body {
			t.Fatalf("read back %q, want %q", got, body)
		}
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d files left in the directory, want only the one written", len(entries))
	}
}

func TestWrite_IntoExistingDirectoryReturnsNoError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.json")
	if err := Write(path, []byte("body")); err != nil {
		t.Fatalf("Write returned %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "body" {
		t.Fatalf("read back %q, %v", got, err)
	}
}

func TestWrite_DirectorySyncFailureAfterRenameIsNotAnError(t *testing.T) {
	orig := syncDir
	t.Cleanup(func() { syncDir = orig })
	syncDir = func(string) error { return errors.New("sync failed") }

	path := filepath.Join(t.TempDir(), "f.json")
	if err := Write(path, []byte("new")); err != nil {
		t.Fatalf("Write returned %v after a successful rename", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("read back %q, want %q", got, "new")
	}
}

func TestSyncDir_MissingDirectoryIsAnError(t *testing.T) {
	err := syncDir(filepath.Join(t.TempDir(), "gone"))
	if err == nil {
		t.Fatal("syncDir should have returned an error for missing directory")
	}
}

func TestWrite_UnmakeableDirectoryIsAnError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(dir, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sub", "f.json")
	if err := Write(path, []byte("new")); err == nil {
		t.Fatal("Write should have returned an error")
	}
	if got, _ := os.ReadFile(dir); string(got) != "old" {
		t.Fatalf("blocker should still read 'old', got %q", got)
	}
}

func TestWrite_UnwritableDirectoryKeepsTheOldFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("skip on root, root ignores the mode")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "f.json")
	if err := Write(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := Write(path, []byte("new")); err == nil {
		t.Fatal("Write should have returned an error")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("file should still read 'old', got %q, %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("directory should hold exactly 1 entry, got %d", len(entries))
	}
}

func TestWrite_FailedRenameLeavesNoLitter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kept-dir")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	keepPath := filepath.Join(path, "keep")
	if err := os.WriteFile(keepPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("new")); err == nil {
		t.Fatal("Write should have returned an error")
	}
	if got, _ := os.ReadFile(keepPath); string(got) != "old" {
		t.Fatalf("path/keep should still read 'old', got %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("parent directory should hold exactly 1 entry, got %d", len(entries))
	}
}
