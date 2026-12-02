//go:build windows

package export

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestStageCopiesAcrossVolumes: Windows refuses a rename onto another
// volume with ERROR_NOT_SAME_DEVICE, not EXDEV, and a stage from a WSL
// distribution's share onto a drive must copy then, not fail.
func TestStageCopiesAcrossVolumes(t *testing.T) {
	renameAcrossVolumes := func(oldPath, newPath string) error {
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: errorNotSameDevice}
	}
	sourcePath := writeSourceFile(t, "payload")
	destinationPath := filepath.Join(t.TempDir(), "dist", "out.tar.gz")
	stagedPath, err := stage(context.Background(), sourcePath, destinationPath, renameAcrossVolumes, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertStagedBeside(t, stagedPath, destinationPath)
	assertFileContent(t, stagedPath, "payload")
	assertFileContent(t, sourcePath, "payload")
}
