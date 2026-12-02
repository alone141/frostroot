//go:build !linux && !windows

package builder

import (
	"errors"
	"os"
)

// recipeDirLocking says that HoldRecipeDir holds nothing here: frostroot
// only builds on Linux (Build returns ErrNotLinux elsewhere), vendor holds
// on Windows too, and this keeps the package compiling on other systems.
const recipeDirLocking = false

// holdRootFallsBackToWorkRoot is never read where recipeDirLocking is
// false.
const holdRootFallsBackToWorkRoot = false

// errNoRecipeDirHolds is what the functions below return, which are never
// called where recipeDirLocking is false.
var errNoRecipeDirHolds = errors.New("recipe directories are held on Linux and Windows only")

// defaultHoldRoot is never called where recipeDirLocking is false.
func defaultHoldRoot(func(string) string, int) (string, error) {
	return "", errNoRecipeDirHolds
}

// lockExclusive is never called where recipeDirLocking is false.
func lockExclusive(string) (*os.File, bool, error) {
	return nil, false, errNoRecipeDirHolds
}

// directoryIdentity is never called where recipeDirLocking is false.
func directoryIdentity(string) (string, bool) {
	return "", false
}
