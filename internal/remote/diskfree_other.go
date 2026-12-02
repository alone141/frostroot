//go:build !linux && !windows

package remote

import "errors"

// diskFreeBytes says that the free space is not known here: frostroot runs
// on Linux and Windows, and elsewhere a disk that fills up still fails the
// write and leaves nothing behind.
func diskFreeBytes(string) (int64, error) {
	return 0, errors.New("free disk space is not known on this system")
}
