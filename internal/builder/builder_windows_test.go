//go:build windows

package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBuildLeavesThePreviousPairWhenTheLockIsOpen: on Windows the lock's
// rename fails in practice because another program holds the previous lock
// open, which Windows refuses to rename over. The previous tarball and lock
// stay as they were, the image just built goes back to the work directory,
// and nothing temporary is left.
func TestBuildLeavesThePreviousPairWhenTheLockIsOpen(t *testing.T) {
	options, _ := newTestOptions(t)
	lockPath := filepath.Join(options.RecipeDir, LockFileName)
	previousTarball := expectedTarballPath(options)
	if err := os.MkdirAll(filepath.Dir(previousTarball), 0o755); err != nil {
		t.Fatal(err)
	}
	previous := map[string]string{lockPath: "previous lock", previousTarball: "previous image"}
	for path, content := range previous {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	openLock, err := os.Open(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = openLock.Close() }() // read-only: closing cannot lose data

	result, err := buildWith(&fakeBootstrapper{}, options)
	if err == nil || !strings.Contains(err.Error(), "placing lock") {
		t.Fatalf("error = %v, want the lock's rename to fail", err)
	}
	for path, want := range previous {
		if content, err := os.ReadFile(path); err != nil || string(content) != want {
			t.Errorf("%s was touched: %q, %v", path, content, err)
		}
	}
	if result.WorkDir == "" {
		t.Fatal("a failed build keeps its work directory")
	}
	if content, err := os.ReadFile(filepath.Join(result.WorkDir, "image.tar.gz")); err != nil || string(content) != "tarball" {
		t.Errorf("the image just built is not back in the work directory: %q, %v", content, err)
	}
	assertNoTemporaryFiles(t, options.RecipeDir)
}
