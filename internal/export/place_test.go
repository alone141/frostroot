package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertNoTemporaryFiles fails the test if dir or its dist/ holds a
// temporary file of a placement.
func assertNoTemporaryFiles(t *testing.T, dir string) {
	t.Helper()
	for _, pattern := range []string{"*.tmp", filepath.Join("dist", "*.tmp")} {
		leftovers, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(leftovers) != 0 {
			t.Fatalf("temporary files left behind: %q", leftovers)
		}
	}
}

// newPlacement returns a placement in a fresh recipe directory: an output
// built in a work directory beside it and, when withLock, a new lock
// written under a temporary name in the recipe directory.
func newPlacement(t *testing.T, withLock bool) (Placement, string) {
	t.Helper()
	recipeDir := t.TempDir()
	workDir := t.TempDir()
	placement := Placement{
		BuiltPath:  filepath.Join(workDir, "image.tar.gz"),
		OutputPath: filepath.Join(recipeDir, "dist", "lab-ubuntu-24.04-amd64.tar.gz"),
		OutputNoun: "tarball",
		LockPath:   filepath.Join(recipeDir, "frostroot.lock"),
	}
	writeExistingFile(t, placement.BuiltPath, "new image")
	if withLock {
		placement.NewLockPath = filepath.Join(recipeDir, ".frostroot.lock.1.tmp")
		writeExistingFile(t, placement.NewLockPath, "new lock")
	}
	return placement, recipeDir
}

func TestPlacePutsTheOutputAndTheLockInPlace(t *testing.T) {
	placement, recipeDir := newPlacement(t, true)
	writeExistingFile(t, placement.LockPath, "previous lock")
	if err := Place(t.Context(), placement, nil); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, placement.OutputPath, "new image")
	assertFileContent(t, placement.LockPath, "new lock")
	assertGone(t, placement.BuiltPath)
	assertGone(t, placement.NewLockPath)
	assertNoTemporaryFiles(t, recipeDir)
}

// TestPlaceWithoutANewLockLeavesTheLock: an offline build reads the lock
// and writes none, so placing its output touches no lock.
func TestPlaceWithoutANewLockLeavesTheLock(t *testing.T) {
	placement, recipeDir := newPlacement(t, false)
	writeExistingFile(t, placement.LockPath, "the lock rebuilt from")
	if err := Place(t.Context(), placement, nil); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, placement.OutputPath, "new image")
	assertFileContent(t, placement.LockPath, "the lock rebuilt from")
	assertNoTemporaryFiles(t, recipeDir)
}

// TestPlaceLeavesThePreviousPairWhenTheLockCannotBePlaced: a directory in
// the lock's place refuses it; the previous image is whole, the new one is
// back where it was built, and nothing temporary is left.
func TestPlaceLeavesThePreviousPairWhenTheLockCannotBePlaced(t *testing.T) {
	placement, recipeDir := newPlacement(t, true)
	writeExistingFile(t, placement.OutputPath, "previous image")
	if err := os.MkdirAll(filepath.Join(placement.LockPath, "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := Place(t.Context(), placement, nil)
	if err == nil || !strings.Contains(err.Error(), "placing lock") {
		t.Fatalf("Place error = %v, want the lock's placing to fail", err)
	}
	assertFileContent(t, placement.OutputPath, "previous image")
	assertFileContent(t, placement.BuiltPath, "new image")
	assertGone(t, placement.NewLockPath)
	assertNoTemporaryFiles(t, recipeDir)
}

// TestPlaceRestoresThePreviousLockWhenTheOutputCannotBePlaced: the lock in
// place and the output's rename refused, by a directory where the output
// goes. The previous lock is back byte for byte, or there is none when
// there was none.
func TestPlaceRestoresThePreviousLockWhenTheOutputCannotBePlaced(t *testing.T) {
	for _, hadPrevious := range []bool{true, false} {
		placement, recipeDir := newPlacement(t, true)
		if hadPrevious {
			writeExistingFile(t, placement.LockPath, "previous lock")
		}
		if err := os.MkdirAll(filepath.Join(placement.OutputPath, "in-the-way"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := Place(t.Context(), placement, nil)
		if err == nil || !strings.Contains(err.Error(), "placing tarball") {
			t.Fatalf("Place error = %v, want the tarball's placing to fail", err)
		}
		if hadPrevious {
			assertFileContent(t, placement.LockPath, "previous lock")
		} else {
			assertGone(t, placement.LockPath)
		}
		assertFileContent(t, placement.BuiltPath, "new image")
		assertNoTemporaryFiles(t, recipeDir)
	}
}

// TestPlaceStopsWhenCanceled: a Ctrl-C before the renames leaves the
// previous pair and puts nothing in place.
func TestPlaceStopsWhenCanceled(t *testing.T) {
	placement, recipeDir := newPlacement(t, true)
	writeExistingFile(t, placement.LockPath, "previous lock")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Place(ctx, placement, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Place error = %v, want context.Canceled", err)
	}
	assertFileContent(t, placement.LockPath, "previous lock")
	assertGone(t, placement.OutputPath)
	assertGone(t, placement.NewLockPath)
	assertFileContent(t, placement.BuiltPath, "new image")
	assertNoTemporaryFiles(t, recipeDir)
}

// TestRestoreLockSaysWhenItCannot: restoreLock was best effort and said
// nothing when it failed, so a build whose tarball could not be placed,
// and whose previous lock could not be put back, left the new lock beside
// the old tarball and reported only the tarball. A directory where the
// lock goes makes both of its ways fail.
func TestRestoreLockSaysWhenItCannot(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "frostroot.lock")
	if err := os.MkdirAll(filepath.Join(lockPath, "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restoreLock(lockPath, []byte("previous lock"), true); err == nil {
		t.Error("putting a previous lock back over a directory reported no error")
	}
	if err := restoreLock(lockPath, nil, false); err == nil {
		t.Error("removing a new lock that is a non-empty directory reported no error")
	}
	assertNoTemporaryFiles(t, dir)
	if err := os.RemoveAll(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := restoreLock(lockPath, []byte("previous lock"), true); err != nil {
		t.Errorf("a restore that can succeed failed: %v", err)
	}
}
