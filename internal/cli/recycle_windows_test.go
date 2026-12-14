//go:build windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestRecycleFolderMovesItAway: a folder with a file in it leaves its
// place, through the real shell32, without a dialog. It lands in the
// Recycle Bin of the drive the test's temporary directory is on, a few
// bytes each run.
func TestRecycleFolderMovesItAway(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "frostroot-recycle-test")
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dist", "image.tar.gz"), []byte("an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := recycleFolderWith(dir, 0); err != nil {
		t.Fatalf("recycleFolderWith = %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// TestRecycleFolderRefusesARelativePath: nothing but a clean absolute path
// reaches the shell, whose idea of the current directory is not ours.
func TestRecycleFolderRefusesARelativePath(t *testing.T) {
	for _, dir := range []string{`images\lab`, `C:\Users\you\..\you\lab`, ""} {
		if err := recycleFolderWith(dir, 0); err == nil {
			t.Errorf("recycleFolderWith(%q) took it", dir)
		}
	}
}
