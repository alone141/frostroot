package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Placement is a finished output and, when the build wrote one, its new
// lock, ready to take their places in a recipe directory.
type Placement struct {
	// BuiltPath is the output where the build left it: a work directory,
	// or the directory the Windows launcher received it into.
	BuiltPath string
	// OutputPath is where the output goes, in dist/.
	OutputPath string
	// OutputNoun names the output in errors: "tarball" or "image".
	OutputNoun string
	// NewLockPath is the new lock, written on the volume of LockPath
	// under a temporary name; "" when the build wrote none, as an offline
	// build does not.
	NewLockPath string
	// LockPath is where the lock goes.
	LockPath string
}

// Place puts the output of placement into place and, before it, the new
// lock, so that the recipe directory holds one image and its lock whatever
// fails. Three steps: the output is staged beside its destination, the slow
// step and the one that runs out of disk; then the lock is renamed into
// place; then the output. The lock's rename is the one that fails in
// practice, on a directory in its way or a file another program holds open
// on a Windows drive, and it fails while the previous output is still
// whole. For the instant between the two renames the lock describes an
// output that is beside it under a temporary name, and should the output's
// rename fail then, the previous lock is put back.
//
// On success the output is at OutputPath, the new lock at LockPath, and
// nothing is left at BuiltPath. On failure the output is back at BuiltPath
// (or, when it had been copied across file systems, still there), the new
// lock is removed, and the previous output and lock are as they were. ctx
// stops a copy across file systems between two chunks, and once the output
// is staged it is checked one last time: after that the renames are
// instant. onCopyProgress may be nil.
func Place(ctx context.Context, placement Placement, onCopyProgress CopyProgressFunc) error {
	newLockPath := placement.NewLockPath
	stagedPath := ""
	fail := func(err error) error {
		// Best effort throughout: placing has already failed, and that
		// error is the one returned.
		if newLockPath != "" {
			_ = os.Remove(newLockPath)
		}
		if stagedPath != "" {
			// The output is beside its destination under a temporary name,
			// waiting for the lock to land. It goes back where it was built,
			// and dist/ is as it was.
			Unstage(stagedPath, placement.BuiltPath)
		}
		return err
	}

	stagedPath, err := Stage(ctx, placement.BuiltPath, placement.OutputPath, onCopyProgress)
	if err != nil {
		return fail(fmt.Errorf("placing %s: %w", placement.OutputNoun, err))
	}
	// The last moment a Ctrl-C can still mean that nothing was written: the
	// renames that follow are instant, and the second puts back what the
	// first replaced only when it fails.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	var previousLock []byte
	lockPlaced, hadPreviousLock := false, false
	if newLockPath != "" {
		previousLock, err = os.ReadFile(placement.LockPath)
		hadPreviousLock = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail(fmt.Errorf("placing lock: reading the previous one: %w", err))
		}
		if err := os.Rename(newLockPath, placement.LockPath); err != nil {
			return fail(fmt.Errorf("placing lock: %w", err))
		}
		newLockPath, lockPlaced = "", true
	}
	if err := os.Rename(stagedPath, placement.OutputPath); err != nil {
		placingErr := fmt.Errorf("placing %s: %w", placement.OutputNoun, err)
		if lockPlaced {
			if restoreErr := restoreLock(placement.LockPath, previousLock, hadPreviousLock); restoreErr != nil {
				// The lock in its place now describes an output that is not
				// there, which is what the order of the renames is for; the
				// person has to know it, or vendor and an offline build
				// would work from it.
				lockName := filepath.Base(placement.LockPath)
				return fail(errors.Join(placingErr, fmt.Errorf("putting the previous %s back: %w; %s now describes an image that was not placed: build again, or restore %s from version control", lockName, restoreErr, lockName, lockName)))
			}
		}
		return fail(placingErr)
	}
	// A copy across file systems left the source where it was built, a
	// rename left nothing; tidying either way, not part of placing.
	_ = os.Remove(placement.BuiltPath)
	return nil
}

// restoreLock undoes the lock's rename after the output it describes did
// not land: the previous lock's bytes go back through a temporary file, or
// the new lock is removed when there was none. Its error is the caller's to
// report beside the failed placement: a lock left in place then describes
// an image that is not there.
func restoreLock(lockPath string, previous []byte, hadPrevious bool) error {
	if !hadPrevious {
		return os.Remove(lockPath)
	}
	temporary, err := CreateTemp(filepath.Dir(lockPath), "."+filepath.Base(lockPath)+".*.tmp")
	if err != nil {
		return err
	}
	path := temporary.Name()
	_, err = temporary.Write(previous)
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(path, lockPath)
	}
	if err != nil {
		_ = os.Remove(path) // the restore failed already, and says so
	}
	return err
}
