//go:build windows

package export

import (
	"errors"
	"syscall"
)

// errorNotSameDevice is ERROR_NOT_SAME_DEVICE, which MoveFileEx, and so
// os.Rename, returns for a move to another volume. The syscall package does
// not name it, and it does not match syscall.EXDEV.
const errorNotSameDevice syscall.Errno = 17

// isCrossVolumeRename reports whether err is Windows refusing to rename a
// file onto another volume, as from a WSL distribution's \\wsl$ share to a
// drive.
func isCrossVolumeRename(err error) bool {
	return errors.Is(err, errorNotSameDevice)
}
